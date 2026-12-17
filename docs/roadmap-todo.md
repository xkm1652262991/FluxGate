# FluxGate 产品定位与演进待办清单（Roadmap & Structured TODOs）

> 本文档明确记录 FluxGate 在对标 `One-API` / `LiteLLM` 后的 **架构取舍边界** 与 **结构化技术 TODO 预留清单**，防止后续演进偏离“企业内部高并发 AI 流量底座”核心目标。

---

## 1. 产品定位声明：企业内部 AI 流量底座（ToB Infra）

FluxGate 的系统管理员（Admin）角色等同于**企业内部架构平台部 / AI Infra 团队的 Token 与预算总管**：
- **核心使用闭环**：由平台管理员统一采买并加密托管各类上游大模型企业账号（OpenAI、Anthropic、DeepSeek、私有化 vLLM/SGLang 等），按部门/业务线建立 **租户（Tenant）**、设置 **总额度或按日/按月自动重置预算**、配置 **RPM/TPM/并发阈值**，并签发 `sk-fg-xxxx` 虚拟密钥分发给业务后端、Agent 服务与研发客户端使用。
- **当前明确不做的范围（Non-Goals）**：
  - 不做面向个人用户的自助注册、个人配额看板与工单中心；
  - 不接个人/C 端充值入口（支付宝、微信、Stripe、兑换码 `redemptions`、分销返佣）；
  - 当下暂不强绑定 40+ 冷门早期非标模型（如旧版文心、讯飞 WebSocket 私有协议），优先通过 `openai` 标准协议族与 `anthropic` 协议覆盖企业 95%+ 算力需求。

---

## 2. 结构化技术 TODO 清单（已预留架构挂载点）

以下能力经团队评审确认属于**二期增强优先级**，暂不在当前 Stage 7 主线阻塞交付，但在核心代码中保留了清晰的扩展边界：

### TODO-1：AI 内容安全护栏与敏感数据脱敏中间件（DLP / PII Guardrails）
- **借鉴来源**：LiteLLM Pre-Call / Post-Call Guardrail Hooks
- **核心场景**：拦截或打码员工/业务系统误传给公有云模型的手机号、身份证号、银行卡号、AK/SK 密钥及 Prompt 注入攻击特征。
- **架构挂载点设计**：
  - 接口契约：`type ContentGuardrail interface { InspectPrompt(ctx, req) (*GuardResult, error); InspectChunk(ctx, chunkText) (string, error) }`
  - 挂入点 1（请求前置）：[relay.go](file:///d:/antigravity-data/learn/FluxGate/internal/proxy/relay.go) 中 `admitRequest` 完成鉴权之后、`QuotaManager.Reserve` 之前执行，若拦截命中则直接返回 `400 content_policy_violation` 且不产生扣费；
  - 挂入点 2（流式后置）：在 SSE `bufio.Reader` 扫描回调中采用轻量正则/AC 自动机做流式滑窗脱敏。

### TODO-2：网关层精确与语义 Prompt 缓存（Exact & Semantic Cache）
- **借鉴来源**：LiteLLM Redis Cache / Qdrant Semantic Cache
- **核心场景**：针对 RAG 检索、客服高频标准问答，在 100% 匹配或向量相似度超阈值时由网关直接吐出缓存结果，将 `TTFT` 降至 `2ms` 且上游账单成本清零。
- **架构挂载点设计**：
  - 在 `RelayHandler.HandleChatCompletions`（及未来 `HandleMessages`）中，仅对 `temperature == 0` 或显式开启缓存开关的非随机请求计算请求体标准化 `SHA-256`；
  - 先查 Redis Key `fg:pcache:<tenant_or_global>:<sha256>`，命中则直接回放流分片（标记响应头 `X-FluxGate-Cache: HIT`），跳过 `LoadBalancer` 与 `QuotaManager.Reserve`。

### TODO-3：离线精确 BPE 分词器兜底（Local `tiktoken` Fallback）
- **当前现状**：[pricing.go](file:///d:/antigravity-data/learn/FluxGate/internal/proxy/pricing.go) 采用 CJK + ASCII 字符密度公式估算输入 Token（`EstimatePromptTokens`），在正常场景下流结束时会使用上游官方返回的真实 `usage` 执行多退少补（零误差）；但在**流吐一半时客户端主动中断（Client Canceled / 499）**的极端情况下，若上游尚未吐出末尾 `usage`，需依赖本地估算值结算。
- **后续改进**：可选按需加载轻量化 BPE 词表（如 `tiktoken-go` `o200k_base` / `cl100k_base`），在 `client_canceled` 分支按已发文本块做精确 Token 核算；注意控制镜像体积与并发池对象复用避免额外 GC 压力。

### TODO-4：远期企业级平台拓展项（Enterprise IAM & Cloud Auth）
1. **企业单点登录（OIDC / SAML / 飞书 / 企微登录）与多级 RBAC**：当团队规模扩展到需要多部门负责人协同自治管理各自租户下的 Key 时，再在 [http.go](file:///d:/antigravity-data/learn/FluxGate/internal/server/http.go) 与 [handler.go](file:///d:/antigravity-data/learn/FluxGate/internal/control/handler.go) 扩展基于 OIDC JWT Claim 的 `Org -> Team -> Key` 分级授权模型。
2. **公有云原生签名渠道适配器**：扩展 `internal/adaptor/` 支持 **AWS Bedrock**（SigV4 请求签名 + `application/vnd.amazon.eventstream` 二进制流解码）与 **GCP Vertex AI**（Service Account OAuth2 Token 自动续期）。
3. **长期可观测接入**：支持 OpenTelemetry OTLP Trace Exporter，对接 Langfuse / Jaeger / Grafana Tempo 查看完整分布式 Trace。

---

## 3. 正在执行中的 Stage 7 分期映射

| 阶段 | 核心范围 | 计划状态 |
| :--- | :--- | :--- |
| **Step 0** | 技术文档补全（`tech-spec.md` v2.0、`roadmap-todo.md`、`stage7-dev-guide.md`） | ✅ 进行中 |
| **Stage 7A** | 跨实例分布式熔断同步（Redis + Pub/Sub）+ 租户/Key 按日/月周期预算自动重置 | 🚧 本次交付 |
| **Stage 7B** | 全链路排障轨迹日志（`/logs` 详情抽屉）+ Prometheus `/metrics` + 飞书/钉钉/Webhook 告警中心（`/alerts`） | 📋 下一迭代 |
| **Stage 7C** | 原生 `POST /v1/messages` 入口（Claude Code CLI 支持）+ 生图 `/v1/images/generations` + 语音 TTS/STT 端点 | 📋 后续迭代 |

---

## 4. 生产加固与架构审计待办清单（P0 / P1 Production Hardening）

> 基于 2026-12-17 上线 GCP 东京生产环境（HTTPS + Kafka + CI/CD）后的全链路源码审计整理。按真实线上风险与性价比分为两个 P0 与一个 P1 阶段推进。

### P0-1：公网安全封口（Security Hardening）✅ 已完成

- [x] **收口公网 `/metrics` 暴露**
  - **现状**：`internal/server/http.go` 直接注册无鉴权 `GET /metrics`，且 `deployments/Caddyfile` 将 `/metrics` 对公网放行，导致渠道名称、实时并发与错误率可被任意访问。
  - **改造**：新增受 JWT 保护的 `GET /api/admin/metrics/prometheus` 供控制台拉取；生产模式下 `/metrics` 强制校验 `FLUXGATE_METRICS_TOKEN` 或管理员 JWT；从 `deployments/Caddyfile` 公网 `@backend` 路径中移除 `/metrics`。
- [x] **管理面登录防爆破与安全比对**
  - **现状**：`internal/control/handler.go` 中 `POST /api/admin/auth/login` 使用明文 `!=` 比对密码且无登录限流/退避。
  - **改造**：改用 `crypto/subtle.ConstantTimeCompare`；增加基于客户端 IP（识别 Caddy `X-Forwarded-For`）的登录失败滑动窗口限流（5 分钟 10 次失败触发 `429` + `Retry-After`）。
- [x] **收紧管理面 CORS 策略**
  - **现状**：`internal/server/http.go` 的 `corsMiddleware` 对全站（含 `/api/admin/*`）返回 `Access-Control-Allow-Origin: *`。
  - **改造**：数据面 `/v1/*` 保留跨域支持；生产模式管理面 `/api/admin/*` 与 `/metrics` 仅允许同源或 `FLUXGATE_ADMIN_CORS_ORIGINS` 白名单 Origin（附 `Vary: Origin`）。
- [x] **管理面出站探测 SSRF 防护**
  - **现状**：渠道测试（`/test`）、模型预览（`/fetch-models-preview`）及告警 Webhook 回调直接请求用户输入的 URL，未拦截云元数据地址（`169.254.169.254`）与内网网段。
  - **改造**：新增 `internal/pkg/netguard` 并在控制面与告警引擎的 `http.Client` 注入安全 `DialContext` 与重定向检查，始终拦截 `169.254.0.0/16` 与云元数据域名，生产模式拦截内网/回环网段并支持 `FLUXGATE_OUTBOUND_ALLOW_HOSTS` 白名单。

### P0-2：核心代理与配额止血（Proxy & Quota Correctness）✅ 已完成

- [x] **放宽上游首包超时，适配慢推理模型**
  - **现状**：`internal/proxy/relay.go` 的 `http.Transport.ResponseHeaderTimeout` 硬编码为 `30s`，慢首字推理模型（DeepSeek-R1 / o1 等）会被误杀 `502` 并触发 3 次重试导致三倍上游计费。
  - **改造**：默认 `ResponseHeaderTimeout` 放宽至 `180s`（支持 `FLUXGATE_UPSTREAM_HEADER_TIMEOUT_SEC` 配置），并在流式读取阶段新增帧间空闲超时 `idleTimeoutReader`（默认 `45s`，支持 `FLUXGATE_STREAM_IDLE_TIMEOUT_SEC`）。
- [x] **严格区分重试错误边界（客户端 4xx 绝不重试）**
  - **现状**：`internal/proxy/relay.go` 在上游返回 `StatusCode >= 400` 时无差别换渠道重试最多 3 次。
  - **改造**：抽离 `isRetryableUpstreamStatus` 统一应用于对话、向量/精排与多模态代理，`400 / 403 / 404 / 422` 立即透传返回且不污染熔断器；仅对 `401 / 402 / 408 / 429 / 5xx` 及网络故障在首字节发出前故障转移。
- [x] **隔离非流式耗时，停止污染 `ewmaTTFT` 与 L3 熔断**
  - **现状**：`internal/proxy/relay.go` 中 `handleNonStreamSuccess` 将整条非流式请求总耗时直接作为 `ttftMs` 传入 `balancer.ReportSuccess`，导致长文本非流式请求超过 `SlowTTFTMs (8000ms)` 误触发 L3 熔断。
  - **改造**：非流式对话、文生图与语音转文字保持原生透传，上报 `ReportSuccess` 时传 `ttftMs = 0`，不再以总耗时污染 `ewmaTTFT` 与慢首字熔断窗口。
- [x] **修复预扣折扣传参并增加按余额动态封顶 `max_tokens`**
  - **现状**：`internal/proxy/relay.go` 调用 `EstimateReserveQuota` 时传入空 `tierGroup`；客户端未传 `max_tokens` 时仅按 `4096` 输出 Token 预扣，长推理输出可击穿余额扣成负数。
  - **改造**：统一传入真实 `tenant.TierGroup` 计算折扣预扣；新增 `MaxAffordableCompletionTokens` 与 `EffectiveAvailableQuota`，当请求未指定 `max_tokens` 时按租户/Key 实时可用余额动态封顶上游 `max_tokens`，兼顾低余额正常放行与防超卖。

### P1：分布式高可用与工程演进（Resilience & Maintainability）✅ 已完成

- [x] **熔断器拆分为双层故障域（Credential/Channel 级 vs Model 级）**
  - **实现**：`internal/balancer/breaker.go` 与 `router.go` 新增 `ReportModelSuccess/Failure` 与 `(Channel, Model)` 子熔断表：`401 / 402` 触发整条 Channel 硬熔断；`429 / 5xx / Slow TTFT` 仅隔离单个 `(Channel, Model)` 并通过 Redis `fg:breaker:ch:<id>:m:<model>` + Pub/Sub 集群同步，`RuntimeStats` 同步暴露 `model_breakers`。
- [x] **长流分段续租（`ExtendReserve`）与租约续命**
  - **实现**：新增 `scripts/lua/quota_extend.lua` 与 `QuotaManager.ExtendReserve`，在 `internal/proxy/stream.go` 流式循环中按 2K Token 估算增量冻结押金并按半租约周期续命 TTL；余额耗尽时主动断开上下游并按已转发量结算。
- [x] **修复 `SyncAPIKeyLimit` 覆写冻结余额与 Reconciler 并发选主**
  - **实现**：`internal/quota/manager.go` 中 `syncKeyIfExistsScript` 改为扣减当前 `frozen` 后回写 `net_avail`；`internal/quota/reconciler.go` 增加 `fg:q:reconciler:lock` Redis 分布式领导者锁；`mysql/memory` 的 `BatchPersistUsage` 改为允许延迟到达的真实结算事件升级 `reconciled` 零费占位行。
- [x] **Redis 异常恢复窗口的分级降级 + 定时账单对账自愈**
  - **实现**：引入 `fg:q:sentinel` 重启探测哨兵、`BillingLag` 实时积压接口与 `EvaluateRecoveryDegradation`：仅对余额低于最大敞口的边缘租户临时降级压低 `max_tokens`（附 `X-FluxGate-Quota-Degraded: true`），高余额租户全速放行；Reconciler 新增 `HealDriftOnce` 在 Lag 归零后自动修复 Redis/MySQL 余额差额。
- [x] **优雅停机排干 WAL 与数据库迁移自动化**
  - **实现**：`KafkaPipeline.Close()` 停机排干本地磁盘 WAL 并等待消费者提交末批 offset；`cmd/fluxgate/main.go` 停机宽限期默认放宽至 `30s`（`FLUXGATE_SHUTDOWN_TIMEOUT_SEC`）；新增 `migrations/embed.go` + `internal/repo/mysql/migrate.go`（`GET_LOCK` 并发保护 + `schema_migrations` 版本表 + `003`/`004` 幂等化）。
- [x] **拆分超大单文件，降低维护复杂度**
  - **实现**：`internal/proxy/relay.go` 拆为 `relay.go` / `admission.go` / `stream.go`；`internal/control/handler.go` 拆为 `handler.go` / `tenants_keys.go` / `channels_observability.go`；`web/src/lib/api.ts` 拆为 `api-client.ts` / `api-admin.ts` / `api-relay.ts`（`api.ts` 保留 barrel 重导出零破坏）。
