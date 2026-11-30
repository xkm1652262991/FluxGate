# FluxGate 阶段 8 开发与架构文档：多云渠道管理与模型治理中心

## 1. 背景与设计目标

在企业生产级 AI 基础设施中，同一个模型往往同时部署在多个异构算力池与云厂商平台上，例如：
- **微软云 Azure OpenAI**：按 `deployment` 粒度路由，采用 `POST /openai/deployments/{deployment}/chat/completions?api-version=2024-10-21` 与 `api-key` 请求头鉴权；
- **中国移动云 MaaS / 公有云算力池**：兼容 OpenAI `Bearer` 协议，但云厂商内部模型 ID 常带有供应商前缀或蒸馏后缀（如 `DeepSeek-R1-Distill-671B`、`Qwen2.5-Max-Prod`）；
- **企业私有云 GPU 集群（vLLM / SGLang / Ollama）**：内网独立地址部署，内部模型标识常使用 HuggingFace 权重名（如 `Qwen/Qwen2.5-72B-Instruct-AWQ`）。

Stage 8 围绕 **“部署形态（Vendor）与底层协议（ProviderType）正交解耦”** 及 **“以标准逻辑模型为中心的双向治理”** 落地了完整前后端能力。

---

## 2. 核心架构设计与代码落点

### 2.1 云厂商与通信协议正交模型
- **数据模型与迁移**：[006_stage8_multicloud_models.sql](file:///d:/antigravity-data/learn/FluxGate/migrations/006_stage8_multicloud_models.sql)、[001_init_schema.sql](file:///d:/antigravity-data/learn/FluxGate/migrations/001_init_schema.sql)
  - `channels` 新增 `vendor`（`azure` | `cmcc` | `private` | `openai` | `anthropic` | `deepseek` | `openai_compat`）、`region`（资源池/机房标识）、`api_version`（Azure `api-version`）；
  - `model_pricings` 升级为统一模型目录与定价主表，新增 `display_name`、`provider_owner`、`context_window`、`capabilities`、`description`，并预置 `qwen-max`、`qwen2.5-72b-instruct`、`deepseek-v3`、`deepseek-r1`、`glm-4-plus`、`bge-m3` 等 18 个常见模型种子。
- **领域层与仓库层**：[entities.go](file:///d:/antigravity-data/learn/FluxGate/internal/domain/entities.go)、[multicloud.go](file:///d:/antigravity-data/learn/FluxGate/internal/domain/multicloud.go)、[mysql/store.go](file:///d:/antigravity-data/learn/FluxGate/internal/repo/mysql/store.go)、[memory/store.go](file:///d:/antigravity-data/learn/FluxGate/internal/repo/memory/store.go)、[router.go](file:///d:/antigravity-data/learn/FluxGate/internal/balancer/router.go)。

### 2.2 Azure OpenAI 原生协议适配器与全模态统一 URL/鉴权构造
- [azure_openai.go](file:///d:/antigravity-data/learn/FluxGate/internal/adaptor/azure_openai.go)、[registry.go](file:///d:/antigravity-data/learn/FluxGate/internal/adaptor/registry.go)：
  - 注册 `azure_openai` Adaptor：将标准请求通过 `model_mapping` 解析为 Azure `deployment` 名称，构造 `/openai/deployments/{deployment}/chat/completions?api-version=...` 并注入 `api-key` 请求头，同时复刻 OpenAI 响应体与流式 SSE 解析状态机。
  - 提供全局复用工具 `BuildUpstreamURL`、`NormalizeBaseURL`（自动消除末尾 `/v1` 与端点 `/v1/...` 拼接产生 `/v1/v1` 的常见问题）与 `ApplyUpstreamAuth`，统一服务 Chat、Anthropic Messages、[embeddings_rerank.go](file:///d:/antigravity-data/learn/FluxGate/internal/proxy/embeddings_rerank.go) 与 [multimodal.go](file:///d:/antigravity-data/learn/FluxGate/internal/proxy/multimodal.go)。
- [mockupstream/server.go](file:///d:/antigravity-data/learn/FluxGate/internal/mockupstream/server.go)：新增 `GET /v1/models`、`GET /openai/models`、Azure `/openai/deployments/{deployment}/*` 路由以及 `api-key` 请求头故障触发支持，可在无外部公网凭据的情况下完整联调测试多云全链路。

### 2.3 管理面运维闭环接口
- [control/handler.go](file:///d:/antigravity-data/learn/FluxGate/internal/control/handler.go)、[control/multicloud.go](file:///d:/antigravity-data/learn/FluxGate/internal/control/multicloud.go)：
  - **`GET /api/admin/models`**：聚合 `model_pricings`、`channels`、P2C/EWMA 运行时状态与熔断状态，输出全局模型目录、绑定健康度、逻辑模型 → 上游映射名视图及 `q` / `model_type` / `vendor` / `bound` 多维筛选。
  - **`POST /api/admin/channels/{id}/test`**：支持带加密密钥解密的安全主动测活（OpenAI/移动云/私有云探测 `/v1/models` 并按需降级 Chat Ping；Azure OpenAI 直接探测部署 `/chat/completions?api-version=...`；Anthropic 探测 `/v1/messages`）。
  - **`POST /api/admin/channels/{id}/fetch-models`**：从上游自动拉取 `/v1/models` 或 Azure `/openai/models`，对比输出新增模型预览（`apply=false`）或一键合并写入 `channels.models` 并广播 Redis Pub/Sub 路由缓存失效（`apply=true`）。

### 2.4 Web 控制台双主题前端与操作入口
- **云厂商配置库**：[vendors.ts](file:///d:/antigravity-data/learn/FluxGate/web/src/lib/vendors.ts)
- **导航与类型接口**：[AppShell.tsx](file:///d:/antigravity-data/learn/FluxGate/web/src/components/AppShell.tsx)、[types.ts](file:///d:/antigravity-data/learn/FluxGate/web/src/lib/types.ts)、[api.ts](file:///d:/antigravity-data/learn/FluxGate/web/src/lib/api.ts)
- **模型管理中心** `/models`：[models/page.tsx](file:///d:/antigravity-data/learn/FluxGate/web/src/app/models/page.tsx) — 展示模型元数据卡片、能力标签、计费单价与多云渠道实时绑定关系，支持「新增/编辑模型」与「一键绑定到渠道（附带映射名设置）」。
- **多云渠道页** `/channels`：[channels/page.tsx](file:///d:/antigravity-data/learn/FluxGate/web/src/app/channels/page.tsx) — 新增云厂商筛选器、微软云 Azure / 中国移动云 / 私有云 vLLM 一键预设模板、可视化 Key-Value `model_mapping` 编辑器、行内「测活」反馈以及「同步模型」弹窗。

---

## 3. 验证清单
1. 单元测试：[azure_openai_test.go](file:///d:/antigravity-data/learn/FluxGate/internal/adaptor/azure_openai_test.go)
2. 端到端集成测试：[e2e_stage8_test.go](file:///d:/antigravity-data/learn/FluxGate/internal/server/e2e_stage8_test.go)（覆盖多云渠道创建、`azure_openai` Chat/Stream/Embeddings 路由、`test`、`fetch-models`、`GET /api/admin/models` 及审计日志校验）
3. 全量竞争测试：`go test -count=1 -race ./...`
4. 前端构建：`npm.cmd run build`
