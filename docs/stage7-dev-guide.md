# FluxGate Stage 7 开发设计说明书 (Stage 7 Development Guide)

> 本文档随 Stage 7A → 7B → 7C 研发进度持续同步更新，详细定义数据库变更、Redis 数据结构、状态机边界条件、HTTP 接口契约以及联调验收方法。

---

## 1. Stage 7 演进总览

| 阶段 | 解决核心痛点 | 关键模块改动 |
| :--- | :--- | :--- |
| **Stage 7A** | 多副本集群下熔断状态孤岛；缺乏按日/按月自动重置预算管控 | `internal/balancer`、`internal/quota`、`scripts/lua`、`internal/repo`、`internal/control`、`web/src/app/tenants` |
| **Stage 7B** | 线上错误/重试轨迹难排查；无 Prometheus `/metrics` 与主动告警推送 | `internal/observability`、`internal/alert`、`web/src/app/{logs,alerts}` |
| **Stage 7C** | 入口只支持 OpenAI 对话协议；缺少图像生成、TTS 合成与 STT 转录端点 | `internal/adaptor`、`internal/proxy`、`internal/mockupstream`、`web/src/app/playground` |

---

## 2. Stage 7A：跨实例分布式熔断协同（Cluster Breaker Sync）

### 2.1 设计目标与约束
- **热路径零 Redis 阻塞**：正常 `SelectChannel` 依然只读取本地内存 `channelState` 原子字段与互斥锁（`< 0.1ms`），绝不因引入集群同步而让每次选路都发起 Redis 网络请求。
- **状态变化秒级收敛**：仅当某节点发生状态迁移（`closed ↔ open`、`closed -> cooling_429`、`-> hard_tripped`、`ResetChannel`）时，才写 Redis 状态键并经由 `Pub/Sub` 广播给所有对等网关实例。
- **新节点冷启动自同步**：刚扩容启动的网关 Pod 通过 `SCAN fg:breaker:ch:*` 在启动瞬间水合（Hydrate）全集群当前尚未过期的熔断/冷却状态。

### 2.2 Redis 协议规范
- **共享状态 Key**：`fg:breaker:ch:<channel_id>`（JSON 负载，`PX/EX` TTL 自动跟随冷却/隔离到期时间）：
  ```json
  {
    "node_id": "019...",
    "channel_id": 12,
    "state": "open",
    "reason": "L3 HTTP 503 threshold exceeded (3/5)",
    "until_unix_ms": 1796000030000,
    "updated_at_ms": 1796000000000
  }
  ```
- **失效与状态广播频道**：`fg:pubsub:breaker`
  - 当 `state == "closed"`（半开全部通过或管理员执行 `POST /api/admin/channels/{id}/reset-breaker`）：执行 `DEL fg:breaker:ch:<id>` 并广播 `"closed"` 事件；
  - 当 `state == "open"` 或 `"cooling_429"`：写入 `PX = max(1000, until_unix_ms - now_ms)` 的键值并广播；
  - 当 `state == "hard_tripped"`（401/402）：写入 `EX = 86400` 并配合 `channelRepo.MarkHardTripped` 持久化至 MySQL。
- **回环抑制**：每条消息携带发出节点的 `node_id`（UUIDv7），本地订阅协程收到 `ev.NodeID == self.nodeID` 时直接忽略，避免自我覆写或二次触发。

### 2.3 状态收敛规则（`applyRemoteSync`）
- 若本地已处于 `hard_tripped`，除非收到来自管理员复位的 `"closed"` 广播，否则拒绝被远端 `open` / `cooling_429` 降级覆盖；
- 若收到过期消息（`until_unix_ms <= now_ms`），直接忽略不施加隔离。

---

## 3. Stage 7A：按日 / 按月周期预算自动重置（Periodic Budgets）

### 3.1 数据模型扩展（Migration `003`）
在 `tenants` 与 `api_keys` 两张表新增相同的 4 个字段（见 [003_stage7a_periodic_budgets.sql](file:///d:/antigravity-data/learn/FluxGate/migrations/003_stage7a_periodic_budgets.sql)）：

| 字段名 | 类型 | 含义说明 |
| :--- | :--- | :--- |
| `budget_period` | `VARCHAR(16) NOT NULL DEFAULT 'none'` | 重置周期：`none`（无周期限制）、`daily`（每日 UTC 0 点清零）、`monthly`（每月 1 日 UTC 0 点清零） |
| `budget_limit_quota` | `BIGINT NOT NULL DEFAULT 0` | 单周期最大可用微元上限；`<= 0` 表示不启用周期封顶 |
| `budget_used_quota` | `BIGINT NOT NULL DEFAULT 0` | 当前记录窗口内已结算消耗（由消费者批量落库累加） |
| `budget_period_key` | `VARCHAR(16) NOT NULL DEFAULT ''` | 对应自然窗口标识：`daily` 为 `YYYYMMDD`，`monthly` 为 `YYYYMM` |

> **关键业务语义**：
> 1. **双保险机制**：生命周期授信池（`TotalQuota - UsedQuota` 与子 Key `QuotaLimit`）与周期预算（`BudgetLimitQuota`）**同时生效（AND 关系）**；
> 2. **独立 Key 子预算特例**：即便某个 API Key 的 `quota_limit == -1`（共享租户大池），只要给它单独配置了 `budget_period = 'daily'` 与 `budget_limit_quota > 0`，依然受自己独立的每日预算封顶约束！

### 3.2 Redis Hash 扩展字段与 Lua 惰性翻篇状态机（Lazy Rollover）
摒弃依赖不可靠外部 Cron 任务准点扫库清零的脆弱方案，采用 **O(1) 惰性自然窗口比对（Lazy Window Rollover）**：

- 在 `fg:q:{t:<tid>}:acct` 和 `fg:q:{t:<tid>}:key:<kid>` 上扩展以下字段：
  - `p_period` (`none|daily|monthly`)、`p_limit`（微元上限）、`p_win`（当前窗口 `YYYYMMDD`/`YYYYMM`）、`p_used`（本窗口已结算）、`p_frozen`（本窗口在途预冻结）。
- **`quota_reserve.lua` 预扣逻辑（`ARGV[6]=day_win`, `ARGV[7]=month_win`）**：
  1. 若 `p_period` 生效且 `p_limit > 0`，计算出期望窗口 `target_win`；
  2. 若 Hash 中的 `p_win ~= target_win`，说明已经跨过午夜 0 点或跨月，直接在此次 Lua 原子执行中认定新窗口 `p_used = 0`、`p_frozen = 0` 并翻篇重置 `p_win = target_win`；
  3. 严格校验 `(p_used + p_frozen + reserve_amt) <= p_limit`，超出立即拒绝并返回 `TENANT_BUDGET_EXCEEDED` 或 `KEY_BUDGET_EXCEEDED`（网关响应 HTTP `402`）；
  4. 将本次冻结时对应的窗口快照 `acct_p_win`、`key_p_win` 记录在订单凭证 `resv:<req_id>` 中。
- **跨零点长流式并发安全边界（Cross-Midnight Safety）**：
  - 假设一条 SSE 流在 `23:59:55`（窗口 `20261130`）预冻了 `1,000` 微元，在 `00:00:05`（窗口已翻篇至 `20261201`）才吐完并触发 `quota_settle.lua` 或 `quota_release.lua`；
  - Lua 脚本通过比对 `resv.acct_p_win == HGET(acct, 'p_win')` 判断归属：若已被新请求翻篇至 `20261201`，则 **不再对新窗口的 `p_frozen` 执行减扣，也不将昨日开销算进今日已用额度**（而生命周期总余额 `avail/frozen` 仍严格按多退少补结清），彻底杜绝 `p_frozen` 下溢为负数或污染新周期额度！

### 3.3 控制面与前端契约（Stage 7A）
- `POST | PATCH /api/admin/tenants`、`POST | PATCH /api/admin/api-keys`：新增 `budget_period`、`budget_limit_quota` 参数校验与实时 Redis 热同步（`SyncTenantBudget` / `SyncAPIKeyLimit`）。
- `GET /api/admin/tenants`、`GET /api/admin/api-keys`：返回窗口归一化后的 `budget_used_quota`、Redis 实时状态 `runtime_budget_used`、`runtime_budget_frozen` 以及下次重置时间戳 `budget_reset_at`。
- 控制台界面：`/tenants` 顶部展示 4 卡片视图，含 **「周期预算管控（自动清零）」** 进度条、下次重置倒计时与一键设置弹窗；每个 Key 支持独立周期预算与限流调整；`/channels` 展示 **「Redis 集群熔断同步」** 状态标识。

---

## 4. Stage 7B：全链路排障回放 + Prometheus 指标 + 内置主动告警中心

### 4.1 数据库扩展（Migration `004`）
1. **`usage_logs` 扩展 5 个排障追踪字段**（见 [004_stage7b_observability_alerts.sql](file:///d:/antigravity-data/learn/FluxGate/migrations/004_stage7b_observability_alerts.sql)）：
   - `endpoint`：请求入口路径（如 `/v1/chat/completions`、`/v1/embeddings`、`/v1/rerank`）；
   - `error_detail`：上游原始错误信息或前置拦截原因（统一经 `domain.SanitizeTraceText` 打码屏蔽 `sk-` / `Bearer` 密钥后截断至 `480` Rune）；
   - `request_summary` / `response_summary`：请求输入摘要与响应文本/工具/向量摘要（脱敏截断保存，拒绝整包大文本持久化拖垮 DB）；
   - `attempts_json`：记录多渠道故障转移过程中的每一次尝试轨迹 `AttemptTrace`（`attempt`、`channel_id`、`provider`、`model`、`status_code`、`latency_ms`、`error`）。
   - 同时对 `402`（额度/预算不足）、`429`（RPM/TPM/并发限流）、`403`（模型白名单拦截）写入 `CostQuota = 0, FinishStatus = "rejected"` 审计记录，**零改动财务流水**即可支持线上排障回看。
2. **新增 `alert_rules` 与 `alert_events` 表**：支持开箱即用预置 3 条规则（渠道熔断、全局 5xx 异常率、租户额度/周期预算超 80%）。

### 4.2 Prometheus 暴露契约（`GET /metrics`）
无外部重量级依赖实现标准 Prometheus Exposition 文本格式（[metrics.go](file:///d:/antigravity-data/learn/FluxGate/internal/observability/metrics.go)）：
- Counter：`fluxgate_requests_total{endpoint,model,status,finish_status}`、`fluxgate_tokens_total{direction,model}`、`fluxgate_cost_micro_quota_total{tenant_id,model}`、`fluxgate_failover_retries_total{model}`、`fluxgate_rejections_total{reason}`、`fluxgate_alerts_fired_total{rule_type,severity}`
- Histogram：`fluxgate_ttft_milliseconds_bucket`、`fluxgate_request_duration_milliseconds_bucket`（`20ms` ~ `10000ms` 桶）
- 实时采集 Gauge（抓取瞬间读取 `Balancer.RuntimeStats`）：`fluxgate_channel_inflight`、`fluxgate_channel_ewma_ttft_ms`、`fluxgate_channel_ewma_tpot_ms`、`fluxgate_channel_healthy`、`fluxgate_channel_breaker_state`

### 4.3 告警引擎与 Webhook 协议（[engine.go](file:///d:/antigravity-data/learn/FluxGate/internal/alert/engine.go)）
- 后台协程每 `15s` 执行 `EvaluateNow`，并支持 `POST /api/admin/alerts/evaluate` 手动立即巡检及 `POST /api/admin/alerts/rules/{id}/test` 连通性测试；
- 通过 Redis `SETNX fg:alert:dedup:<key> EX <cooldown_sec>`（降级使用本地并发 Map）保证同一目标在冷却窗口内绝不重复刷屏；
- 支持 **飞书 (`feishu`)、钉钉 (`dingtalk`)、企业微信 (`wecom`)、通用 JSON (`generic`)** 四种 Webhook 格式；控制台新增 **`/logs`** 与 **`/alerts`** 页面。

---

## 5. Stage 7C：原生 `/v1/messages` 入站与图像 / 语音多模态端点（已完成）

### 5.1 原生 Anthropic Messages 入站协议（`POST /v1/messages`）
- **双 Header 鉴权（[relay.go](file:///d:/antigravity-data/learn/FluxGate/internal/proxy/relay.go)）**：`authenticate(r)` 优先解析 `Authorization: Bearer sk-fg-...`，若缺失则自动回退读取 `x-api-key` 请求头；同时在 `corsMiddleware` 放行 `x-api-key, anthropic-version, anthropic-beta`，可直接兼容 Claude Code CLI、Anthropic 官方 SDK 以及浏览器演示台。
- **双向 IR 转译与 SSE 封装状态机（[anthropic_inbound.go](file:///d:/antigravity-data/learn/FluxGate/internal/adaptor/anthropic_inbound.go)、[messages.go](file:///d:/antigravity-data/learn/FluxGate/internal/proxy/messages.go)）**：
  1. `ParseAnthropicInboundRequest` 将 Anthropic 请求（`system` 字符串或文本块数组、`messages` 中的 `text` / `image` / `tool_use` / `tool_result`、`tools.input_schema`、`tool_choice`）规范化为统一的 `domain.ChatCompletionRequest`，注意在同一条 `user` 消息中自动将 `tool_result` 提取为独立的 `tool` 角色消息并置于后续 `user` 文本之前，以严格满足 OpenAI 消息序列规范；
  2. 随后沿用 FluxGate 同一套 P2C + EWMA 路由与故障转移热路径：命中 `anthropic` 渠道则直通 Claude Messages 协议，若 Claude 渠道异常降级至 `openai`/`deepseek` 渠道，也能实现**跨协议透明 Failover**；
  3. 回程渲染由 `FormatAnthropicNonStreamResponse`（非流式）与 `AnthropicSSEWriter`（流式）负责，后者维护当前激活块类型（`thinking` / `text` / `tool_use`）与递增值下标，按需自动签发 `message_start` → `content_block_start` → `content_block_delta`（`thinking_delta` / `text_delta` / `input_json_delta`）→ `content_block_stop` → `message_delta` → `message_stop`。

### 5.2 多模态端点与差异化定价体系（`005` 迁移）
在保持 `model_pricings` 零破坏性变更的前提下（见 [005_stage7c_multimodal_pricings.sql](file:///d:/antigravity-data/learn/FluxGate/migrations/005_stage7c_multimodal_pricings.sql) 与 [pricing.go](file:///d:/antigravity-data/learn/FluxGate/internal/proxy/pricing.go)），扩展三种非文本 `model_type` 及其专用接口（[multimodal.go](file:///d:/antigravity-data/learn/FluxGate/internal/proxy/multimodal.go)）：

| 端点 | `model_type` | 默认种子与计量语义 | 流转与安全边界 |
| :--- | :--- | :--- | :--- |
| **`POST /v1/images/generations`** | `image` | `dall-e-3` / `gpt-image-1`（`per_call_micro=20000`，即 \$0.04/张），按 `n × 画质(hd ×2.0, low ×0.5) × 分辨率(竖/横版 ×1.5, 小图 ×0.5) × 分组折扣` | 支持多兆 `b64_json`（最大 `32MB`）与 `url` 响应体透传，按实际生成张数精确 `Settle` |
| **`POST /v1/audio/speech`** | `audio_tts` | `tts-1`（`7500 mq/1K 字符`）、`tts-1-hd`（`15000 mq/1K 字符`），按 UTF-8 字符数 `RuneCount` 精确计费 | 响应头就绪后直接 `io.Copy` 零缓存透传 `audio/wav` / `audio/mpeg` 二进制音频流 |
| **`POST /v1/audio/transcriptions`** | `audio_stt` | `whisper-1`（`input_micro_per_1k=50000`，即 `50 mq/秒`），按音频时长秒数（`verbose_json.duration` 或按 `16KB/s` 字节数兜底估算）计费 | 单文件限制 `≤25MB`；预先抽取 `model` 与字节数完成限流与按保守码率 `Reserve`，故障转移发生模型映射时自动重写 `model` 表单域并复用同一缓冲区重试 |

### 5.3 联调测试台（[playground/page.tsx](file:///d:/antigravity-data/learn/FluxGate/web/src/app/playground/page.tsx)）
- 升级 [server.go](file:///d:/antigravity-data/learn/FluxGate/internal/mockupstream/server.go) 真实支持图像 SVG Data URI / `b64_json` 生成、真实可播放 8kHz 双音阶 `.wav` 合成与 Multipart 转写响应；
- `/playground` 演练场支持 `Claude 原生 (/v1/messages)`、`文生图 (Images)` 与 `语音 TTS → 一键送入 Whisper STT 闭环` 调试。
