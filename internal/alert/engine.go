// Package alert evaluates monitoring rules (channel breaker trips, 5xx error rate spikes,
// and tenant budget exhaustion) with cooldown deduplication and multi-channel Webhook delivery.
package alert

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/xukunming/fluxgate/internal/balancer"
	"github.com/xukunming/fluxgate/internal/domain"
	"github.com/xukunming/fluxgate/internal/observability"
	"github.com/xukunming/fluxgate/internal/pkg/netguard"
	"github.com/xukunming/fluxgate/internal/quota"
)

// Engine evaluates persisted AlertRule policies and dispatches Feishu/DingTalk/WeCom/Generic webhooks.
type Engine struct {
	alertRepo  domain.AlertRepo
	tenantRepo domain.TenantRepo
	ledgerRepo domain.LedgerRepo
	balancer   *balancer.Router
	quotaMgr   *quota.Manager
	rdb        *redis.Client
	metrics    *observability.Registry
	client     *http.Client
	netPolicy  netguard.Policy
	log        *slog.Logger

	mu     sync.Mutex
	lastAt map[string]time.Time
}

// NewEngine constructs an alerting Engine.
func NewEngine(
	alertRepo domain.AlertRepo,
	tenantRepo domain.TenantRepo,
	ledgerRepo domain.LedgerRepo,
	bal *balancer.Router,
	quotaMgr *quota.Manager,
	rdb *redis.Client,
	metrics *observability.Registry,
	log *slog.Logger,
) *Engine {
	if log == nil {
		log = slog.Default()
	}
	defaultPolicy := netguard.Policy{AllowPrivate: true}
	return &Engine{
		alertRepo:  alertRepo,
		tenantRepo: tenantRepo,
		ledgerRepo: ledgerRepo,
		balancer:   bal,
		quotaMgr:   quotaMgr,
		rdb:        rdb,
		metrics:    metrics,
		client:     netguard.NewSafeHTTPClient(5*time.Second, defaultPolicy),
		netPolicy:  defaultPolicy,
		log:        log,
		lastAt:     make(map[string]time.Time),
	}
}

// SetOutboundPolicy updates the SSRF outbound network policy used for webhook delivery.
func (e *Engine) SetOutboundPolicy(policy netguard.Policy) {
	if e == nil {
		return
	}
	e.netPolicy = policy
	e.client = netguard.NewSafeHTTPClient(5*time.Second, policy)
}

// Start launches periodic background evaluation until ctx is canceled.
func (e *Engine) Start(ctx context.Context, interval time.Duration) {
	if e == nil || e.alertRepo == nil || interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := e.EvaluateNow(ctx); err != nil {
					e.log.Warn("alert evaluation pass failed", slog.Any("err", err))
				}
			}
		}
	}()
}

// EvaluateNow inspects live runtime state against all enabled rules and emits deduplicated events.
func (e *Engine) EvaluateNow(ctx context.Context) ([]domain.AlertEvent, error) {
	if e == nil || e.alertRepo == nil {
		return nil, nil
	}
	rules, err := e.alertRepo.ListRules(ctx)
	if err != nil {
		return nil, err
	}

	var emitted []domain.AlertEvent
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		switch rule.RuleType {
		case "breaker_open":
			emitted = append(emitted, e.evalBreakerRule(ctx, rule)...)
		case "error_rate":
			emitted = append(emitted, e.evalErrorRateRule(ctx, rule)...)
		case "budget_threshold":
			emitted = append(emitted, e.evalBudgetRule(ctx, rule)...)
		}
	}
	return emitted, nil
}

// SendTestAlert immediately fires a synthetic test alert bypassing cooldown deduplication.
func (e *Engine) SendTestAlert(ctx context.Context, rule *domain.AlertRule) (*domain.AlertEvent, error) {
	if e == nil || e.alertRepo == nil || rule == nil {
		return nil, domain.ErrInvalidRequest("alert rule is required", nil)
	}
	ev := domain.AlertEvent{
		RuleID:    rule.ID,
		RuleName:  rule.Name,
		RuleType:  rule.RuleType,
		Severity:  "info",
		DedupKey:  fmt.Sprintf("test:%d:%d", rule.ID, time.Now().UnixMilli()),
		Title:     "[连通性测试] " + rule.Name,
		Message:   fmt.Sprintf("FluxGate 监控告警中心 Webhook 测试通知（类型=%s，阈值=%d）。", rule.WebhookType, rule.ThresholdValue),
		CreatedAt: time.Now().UTC(),
	}
	ev.WebhookStatus, ev.WebhookError = e.dispatchWebhook(ctx, rule.WebhookType, rule.WebhookURL, &ev)
	if err := e.alertRepo.CreateEvent(ctx, &ev); err != nil {
		return nil, err
	}
	if e.metrics != nil {
		e.metrics.IncAlertFired(rule.RuleType, ev.Severity)
	}
	return &ev, nil
}

func (e *Engine) evalBreakerRule(ctx context.Context, rule domain.AlertRule) []domain.AlertEvent {
	if e.balancer == nil {
		return nil
	}
	stats, err := e.balancer.RuntimeStats(ctx)
	if err != nil {
		return nil
	}
	var tripped []balancer.ChannelRuntimeStat
	for _, st := range stats {
		if st.BreakerState == "open" || st.BreakerState == "hard_tripped" || st.BreakerState == "cooling_429" {
			tripped = append(tripped, st)
		}
	}
	threshold := max(1, rule.ThresholdValue)
	if len(tripped) < threshold {
		return nil
	}

	var out []domain.AlertEvent
	for _, st := range tripped {
		dedupKey := fmt.Sprintf("rule:%d:ch:%d:%s", rule.ID, st.ChannelID, st.BreakerState)
		if !e.claimCooldown(ctx, dedupKey, rule.CooldownSec) {
			continue
		}
		severity := "warning"
		if st.BreakerState == "open" || st.BreakerState == "hard_tripped" {
			severity = "critical"
		}
		ev := e.emitRuleAlert(ctx, rule, severity, dedupKey,
			fmt.Sprintf("上游渠道 #%d (%s) 进入 %s 状态", st.ChannelID, st.Name, st.BreakerState),
			fmt.Sprintf("渠道 %s (%s) 触发熔断保护：%s（当前并发=%d，窗口失败=%d/%d）",
				st.Name, st.ProviderType, st.TripReason, st.Inflight, st.WindowFailures, st.WindowRequests),
		)
		if ev != nil {
			out = append(out, *ev)
		}
	}
	return out
}

func (e *Engine) evalErrorRateRule(ctx context.Context, rule domain.AlertRule) []domain.AlertEvent {
	if e.ledgerRepo == nil {
		return nil
	}
	logs, err := e.ledgerRepo.ListUsageLogs(ctx, domain.UsageLogFilter{Limit: 100})
	if err != nil || len(logs) == 0 {
		return nil
	}
	cutoff := time.Now().UTC().Add(-10 * time.Minute)
	var total, bad5xx int
	for _, row := range logs {
		if !row.CreatedAt.IsZero() && row.CreatedAt.Before(cutoff) {
			continue
		}
		total++
		if row.StatusCode >= 500 || row.FinishStatus == "upstream_error" {
			bad5xx++
		}
	}
	if total < 5 {
		return nil
	}
	ratePct := (bad5xx * 100) / total
	threshold := max(1, rule.ThresholdValue)
	if ratePct < threshold {
		return nil
	}
	dedupKey := fmt.Sprintf("rule:%d:errrate", rule.ID)
	if !e.claimCooldown(ctx, dedupKey, rule.CooldownSec) {
		return nil
	}
	ev := e.emitRuleAlert(ctx, rule, "critical", dedupKey,
		fmt.Sprintf("全局上游异常率飙升至 %d%%（阈值 %d%%）", ratePct, threshold),
		fmt.Sprintf("近 10 分钟采样 %d 次请求中共有 %d 次上游失败/5xx 异常（错误率 %d%%），请立即前往调用排障页排查渠道状态。", total, bad5xx, ratePct),
	)
	if ev == nil {
		return nil
	}
	return []domain.AlertEvent{*ev}
}

func (e *Engine) evalBudgetRule(ctx context.Context, rule domain.AlertRule) []domain.AlertEvent {
	if e.tenantRepo == nil {
		return nil
	}
	tenants, err := e.tenantRepo.List(ctx)
	if err != nil {
		return nil
	}
	now := time.Now().UTC()
	threshold := max(1, rule.ThresholdValue)
	var out []domain.AlertEvent

	for _, t := range tenants {
		bestPct := 0
		bestLabel := ""

		if t.BudgetLimitQuota > 0 && domain.NormalizeBudgetPeriod(t.BudgetPeriod) != domain.BudgetPeriodNone {
			var bUsed, bFrozen int64
			if e.quotaMgr != nil {
				bUsed, bFrozen, _ = e.quotaMgr.GetTenantRuntimeBudget(ctx, &t)
			} else {
				bUsed = domain.EffectiveBudgetUsed(t.BudgetPeriod, t.BudgetPeriodKey, t.BudgetUsedQuota, now)
			}
			pct := int(((bUsed + bFrozen) * 100) / t.BudgetLimitQuota)
			if pct >= bestPct {
				bestPct = pct
				bestLabel = fmt.Sprintf("周期预算(%s)已使用 %d/%d mq (%d%%)", t.BudgetPeriod, bUsed+bFrozen, t.BudgetLimitQuota, pct)
			}
		}

		if t.TotalQuota > 0 {
			consumed := t.UsedQuota
			if e.quotaMgr != nil {
				if avail, _, ok, qErr := e.quotaMgr.GetTenantRuntimeQuota(ctx, t.ID); qErr == nil && ok {
					consumed = max(int64(0), t.TotalQuota-avail)
				}
			}
			pct := int((consumed * 100) / t.TotalQuota)
			if pct >= bestPct {
				bestPct = pct
				bestLabel = fmt.Sprintf("授信总额已消耗 %d/%d mq (%d%%)", consumed, t.TotalQuota, pct)
			}
		}

		if bestPct < threshold {
			continue
		}
		dedupKey := fmt.Sprintf("rule:%d:tenant:%d", rule.ID, t.ID)
		if !e.claimCooldown(ctx, dedupKey, rule.CooldownSec) {
			continue
		}
		severity := "warning"
		if bestPct >= 95 {
			severity = "critical"
		}
		ev := e.emitRuleAlert(ctx, rule, severity, dedupKey,
			fmt.Sprintf("租户 #%d (%s) 配额消耗达 %d%%", t.ID, t.Name, bestPct),
			fmt.Sprintf("工作空间「%s」已超过预警阈值 %d%%：%s。", t.Name, threshold, bestLabel),
		)
		if ev != nil {
			out = append(out, *ev)
		}
	}
	return out
}

func (e *Engine) emitRuleAlert(ctx context.Context, rule domain.AlertRule, severity, dedupKey, title, message string) *domain.AlertEvent {
	ev := domain.AlertEvent{
		RuleID:    rule.ID,
		RuleName:  rule.Name,
		RuleType:  rule.RuleType,
		Severity:  severity,
		DedupKey:  dedupKey,
		Title:     title,
		Message:   message,
		CreatedAt: time.Now().UTC(),
	}
	ev.WebhookStatus, ev.WebhookError = e.dispatchWebhook(ctx, rule.WebhookType, rule.WebhookURL, &ev)
	if err := e.alertRepo.CreateEvent(ctx, &ev); err != nil {
		e.log.Warn("persist alert event failed", slog.Any("err", err))
		return nil
	}
	if e.metrics != nil {
		e.metrics.IncAlertFired(rule.RuleType, ev.Severity)
	}
	return &ev
}

func (e *Engine) claimCooldown(ctx context.Context, dedupKey string, cooldownSec int) bool {
	if cooldownSec <= 0 {
		cooldownSec = 300
	}
	if e.rdb != nil {
		ok, err := e.rdb.SetNX(ctx, "fg:alert:dedup:"+dedupKey, "1", time.Duration(cooldownSec)*time.Second).Result()
		if err == nil {
			return ok
		}
	}
	now := time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	if prev, ok := e.lastAt[dedupKey]; ok && now.Sub(prev) < time.Duration(cooldownSec)*time.Second {
		return false
	}
	e.lastAt[dedupKey] = now
	return true
}

func (e *Engine) dispatchWebhook(ctx context.Context, webhookType, webhookURL string, ev *domain.AlertEvent) (status string, errText string) {
	target := strings.TrimSpace(webhookURL)
	if target == "" {
		return "skipped", ""
	}
	if err := e.netPolicy.ValidateURL(target); err != nil {
		return "failed", domain.SanitizeTraceText(err.Error(), 200)
	}

	var payload any
	textLine := fmt.Sprintf("[FluxGate %s] %s\n%s", strings.ToUpper(ev.Severity), ev.Title, ev.Message)
	switch strings.ToLower(strings.TrimSpace(webhookType)) {
	case "feishu":
		payload = map[string]any{
			"msg_type": "text",
			"content":  map[string]string{"text": textLine},
		}
	case "dingtalk", "wecom":
		payload = map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": textLine},
		}
	default:
		payload = map[string]any{
			"service":   "fluxgate",
			"rule_id":   ev.RuleID,
			"rule_name": ev.RuleName,
			"rule_type": ev.RuleType,
			"severity":  ev.Severity,
			"title":     ev.Title,
			"message":   ev.Message,
			"timestamp": ev.CreatedAt.Format(time.RFC3339),
		}
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return "failed", domain.SanitizeTraceText(err.Error(), 200)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(raw))
	if err != nil {
		return "failed", domain.SanitizeTraceText(err.Error(), 200)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		return "failed", domain.SanitizeTraceText(err.Error(), 200)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return "sent", ""
	}
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	return "failed", domain.SanitizeTraceText(fmt.Sprintf("HTTP %d %s", resp.StatusCode, string(snippet)), 240)
}
