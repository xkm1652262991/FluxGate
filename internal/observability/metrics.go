// Package observability exposes lightweight, zero-dependency Prometheus /metrics
// counters, latency histograms, and live per-channel balancer gauges.
package observability

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/xukunming/fluxgate/internal/domain"
)

var latencyBucketsMs = []float64{20, 50, 100, 200, 500, 1000, 2000, 5000, 10000}

// ChannelMetricSnapshot decouples Prometheus channel gauges from internal balancer structs.
type ChannelMetricSnapshot struct {
	ChannelID    uint64
	Name         string
	ProviderType string
	Inflight     int64
	EWMATTFTMs   float64
	EWMATPOTMs   float64
	BreakerState string
	Healthy      bool
}

type histogramData struct {
	buckets []uint64 // len == len(latencyBucketsMs)
	count   uint64
	sum     float64
}

func newHistogramData() *histogramData {
	return &histogramData{buckets: make([]uint64, len(latencyBucketsMs))}
}

func (h *histogramData) observe(v float64) {
	h.count++
	h.sum += v
	for i, upper := range latencyBucketsMs {
		if v <= upper {
			h.buckets[i]++
		}
	}
}

// Registry aggregates FluxGate telemetry and renders standard Prometheus text exposition format.
type Registry struct {
	mu              sync.RWMutex
	requestsTotal   map[string]uint64
	tokensTotal     map[string]uint64
	costQuotaTotal  map[string]int64
	retriesTotal    map[string]uint64
	rejectionsTotal map[string]uint64
	alertsTotal     map[string]uint64
	ttftHist        *histogramData
	durationHist    *histogramData

	channelStatsFn func(context.Context) ([]ChannelMetricSnapshot, error)
}

// NewRegistry creates an empty Prometheus metrics Registry.
func NewRegistry() *Registry {
	return &Registry{
		requestsTotal:   make(map[string]uint64),
		tokensTotal:     make(map[string]uint64),
		costQuotaTotal:  make(map[string]int64),
		retriesTotal:    make(map[string]uint64),
		rejectionsTotal: make(map[string]uint64),
		alertsTotal:     make(map[string]uint64),
		ttftHist:        newHistogramData(),
		durationHist:    newHistogramData(),
	}
}

// SetChannelStatsFn registers a live callback used when scraping /metrics.
func (r *Registry) SetChannelStatsFn(fn func(context.Context) ([]ChannelMetricSnapshot, error)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.channelStatsFn = fn
}

// ObserveUsageEvent records request counters, token counters, billing cost, retries, and latency histograms.
func (r *Registry) ObserveUsageEvent(ev domain.UsageSettledEvent) {
	if r == nil {
		return
	}
	endpoint := ev.Endpoint
	if endpoint == "" {
		endpoint = "/v1/chat/completions"
	}
	model := ev.RequestedModel
	if model == "" {
		model = "unknown"
	}
	finish := ev.FinishStatus
	if finish == "" {
		finish = "ok"
	}

	reqKey := fmt.Sprintf(`endpoint="%s",model="%s",status="%d",finish_status="%s"`,
		escapeLabel(endpoint), escapeLabel(model), ev.StatusCode, escapeLabel(finish))

	r.mu.Lock()
	defer r.mu.Unlock()

	r.requestsTotal[reqKey]++
	if ev.PromptTokens > 0 {
		r.tokensTotal[fmt.Sprintf(`direction="prompt",model="%s"`, escapeLabel(model))] += uint64(ev.PromptTokens)
	}
	if ev.CompletionTokens > 0 {
		r.tokensTotal[fmt.Sprintf(`direction="completion",model="%s"`, escapeLabel(model))] += uint64(ev.CompletionTokens)
	}
	if ev.CostQuota > 0 {
		r.costQuotaTotal[fmt.Sprintf(`tenant_id="%d",model="%s"`, ev.TenantID, escapeLabel(model))] += ev.CostQuota
	}
	if ev.RetryCount > 0 {
		r.retriesTotal[fmt.Sprintf(`model="%s"`, escapeLabel(model))] += uint64(ev.RetryCount)
	}
	if ev.TTFTMs > 0 {
		r.ttftHist.observe(float64(ev.TTFTMs))
	}
	if ev.TotalLatencyMs >= 0 {
		r.durationHist.observe(float64(ev.TotalLatencyMs))
	}
}

// IncRejection increments request admission rejection counters (402/403/429).
func (r *Registry) IncRejection(reason string) {
	if r == nil {
		return
	}
	if reason == "" {
		reason = "unknown"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rejectionsTotal[fmt.Sprintf(`reason="%s"`, escapeLabel(reason))]++
}

// IncAlertFired increments emitted monitoring alert counters.
func (r *Registry) IncAlertFired(ruleType, severity string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.alertsTotal[fmt.Sprintf(`rule_type="%s",severity="%s"`, escapeLabel(ruleType), escapeLabel(severity))]++
}

// ServeHTTP renders Prometheus text exposition output (GET /metrics).
func (r *Registry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	var b strings.Builder

	r.mu.RLock()
	reqs := cloneMap(r.requestsTotal)
	toks := cloneMap(r.tokensTotal)
	costs := cloneIntMap(r.costQuotaTotal)
	retries := cloneMap(r.retriesTotal)
	rejects := cloneMap(r.rejectionsTotal)
	alerts := cloneMap(r.alertsTotal)
	ttftSnap := cloneHist(r.ttftHist)
	durSnap := cloneHist(r.durationHist)
	chFn := r.channelStatsFn
	r.mu.RUnlock()

	writeCounterSection(&b, "fluxgate_requests_total", "Total number of LLM gateway requests processed.", reqs)
	writeCounterSection(&b, "fluxgate_tokens_total", "Total number of prompt and completion tokens processed.", toks)
	writeIntCounterSection(&b, "fluxgate_cost_micro_quota_total", "Total settled billing quota in micro_quota (500000 = 1 USD).", costs)
	writeCounterSection(&b, "fluxgate_failover_retries_total", "Total number of transparent upstream failover attempts.", retries)
	writeCounterSection(&b, "fluxgate_rejections_total", "Total admission rejections due to rate limits, budgets, or ACLs.", rejects)
	writeCounterSection(&b, "fluxgate_alerts_fired_total", "Total number of monitoring alerts triggered.", alerts)

	writeHistSection(&b, "fluxgate_ttft_milliseconds", "Time-to-First-Token histogram in milliseconds.", ttftSnap)
	writeHistSection(&b, "fluxgate_request_duration_milliseconds", "End-to-end request duration histogram in milliseconds.", durSnap)

	if chFn != nil {
		if stats, err := chFn(req.Context()); err == nil && len(stats) > 0 {
			b.WriteString("# HELP fluxgate_channel_inflight Active in-flight requests per upstream channel.\n")
			b.WriteString("# TYPE fluxgate_channel_inflight gauge\n")
			for _, st := range stats {
				fmt.Fprintf(&b, "fluxgate_channel_inflight{channel_id=%q,name=%q,provider=%q} %d\n",
					strconv.FormatUint(st.ChannelID, 10), st.Name, st.ProviderType, st.Inflight)
			}
			b.WriteString("# HELP fluxgate_channel_ewma_ttft_ms Smoothed EWMA Time-To-First-Token in milliseconds.\n")
			b.WriteString("# TYPE fluxgate_channel_ewma_ttft_ms gauge\n")
			for _, st := range stats {
				fmt.Fprintf(&b, "fluxgate_channel_ewma_ttft_ms{channel_id=%q,name=%q,provider=%q} %.3f\n",
					strconv.FormatUint(st.ChannelID, 10), st.Name, st.ProviderType, st.EWMATTFTMs)
			}
			b.WriteString("# HELP fluxgate_channel_ewma_tpot_ms Smoothed EWMA Time-Per-Output-Token in milliseconds.\n")
			b.WriteString("# TYPE fluxgate_channel_ewma_tpot_ms gauge\n")
			for _, st := range stats {
				fmt.Fprintf(&b, "fluxgate_channel_ewma_tpot_ms{channel_id=%q,name=%q,provider=%q} %.3f\n",
					strconv.FormatUint(st.ChannelID, 10), st.Name, st.ProviderType, st.EWMATPOTMs)
			}
			b.WriteString("# HELP fluxgate_channel_healthy Whether upstream channel breaker is closed and healthy (1=healthy, 0=isolated).\n")
			b.WriteString("# TYPE fluxgate_channel_healthy gauge\n")
			for _, st := range stats {
				v := 0
				if st.Healthy {
					v = 1
				}
				fmt.Fprintf(&b, "fluxgate_channel_healthy{channel_id=%q,name=%q,provider=%q} %d\n",
					strconv.FormatUint(st.ChannelID, 10), st.Name, st.ProviderType, v)
			}
			b.WriteString("# HELP fluxgate_channel_breaker_state Current upstream circuit-breaker state gauge (1=active).\n")
			b.WriteString("# TYPE fluxgate_channel_breaker_state gauge\n")
			for _, st := range stats {
				fmt.Fprintf(&b, "fluxgate_channel_breaker_state{channel_id=%q,name=%q,provider=%q,state=%q} 1\n",
					strconv.FormatUint(st.ChannelID, 10), st.Name, st.ProviderType, st.BreakerState)
			}
		}
	}

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b.String()))
}

func escapeLabel(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return s
}

func cloneMap(src map[string]uint64) map[string]uint64 {
	out := make(map[string]uint64, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func cloneIntMap(src map[string]int64) map[string]int64 {
	out := make(map[string]int64, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func cloneHist(h *histogramData) histogramData {
	return histogramData{
		buckets: append([]uint64(nil), h.buckets...),
		count:   h.count,
		sum:     h.sum,
	}
}

func writeCounterSection(b *strings.Builder, name, help string, vals map[string]uint64) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s counter\n", name, help, name)
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(b, "%s{%s} %d\n", name, k, vals[k])
	}
}

func writeIntCounterSection(b *strings.Builder, name, help string, vals map[string]int64) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s counter\n", name, help, name)
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(b, "%s{%s} %d\n", name, k, vals[k])
	}
}

func writeHistSection(b *strings.Builder, name, help string, h histogramData) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s histogram\n", name, help, name)
	for i, upper := range latencyBucketsMs {
		fmt.Fprintf(b, "%s_bucket{le=%q} %d\n", name, strconv.FormatFloat(upper, 'f', -1, 64), h.buckets[i])
	}
	fmt.Fprintf(b, "%s_bucket{le=\"+Inf\"} %d\n", name, h.count)
	fmt.Fprintf(b, "%s_sum %.3f\n", name, h.sum)
	fmt.Fprintf(b, "%s_count %d\n", name, h.count)
}
