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
