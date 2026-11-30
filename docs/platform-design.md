# FluxGate 企业模型网关平台架构与技术设计文档

> **文档状态**：正式设计基线（迭代演进主文档）  
> **当前版本**：`v1.1`（对应代码基线：`Stage 9A` / `master`）  
> **适用对象**：平台架构师、后端与网关研发、运维 SRE、安全合规与接入方研发负责人  
> **配套参考**：[tech-spec.md](file:///d:/antigravity-data/learn/FluxGate/docs/tech-spec.md)（底层契约与 Lua 细节） · [benchmark-report.md](file:///d:/antigravity-data/learn/FluxGate/docs/benchmark-report.md)（实测压测报告） · [stage9a-credentials-model-binding.md](file:///d:/antigravity-data/learn/FluxGate/docs/stage9a-credentials-model-binding.md)（Stage 9A 专题文档） · [roadmap-todo.md](file:///d:/antigravity-data/learn/FluxGate/docs/roadmap-todo.md)

---

## 核心结论与技术栈总览

> **定位宣言**：**FluxGate** 不是简单的 LLM 反向代理转发器，而是**企业级 AI 基础设施的统一流量入口、高并发调度中枢、成本安全边界与全链路治理平台**。  
> **核心价值**：以单一 Go 高并发控制面+数据面底座，在不引入重型异构网关链路（`APISIX + etcd + Java`）的前提下，原生提供**分布式三维限流、两阶段原子配额预扣与崩溃自愈、流式感知 Peak-EWMA + P2C 多云路由、多协议透明互转、以及分区有序可对账流水**。

| 架构层级 | FluxGate 当前选型 | 核心职责 | 运行模式 / 说明 |
| :--- | :--- | :--- | :--- |
| **前端管理台** | TypeScript + React + Next.js 15 + Tailwind CSS + Recharts | 多云渠道、外部凭证、模型目录、虚拟密钥与配额账本、调用排障、告警中心、流式演练场 | 亮色默认 + 暗黑双主题，静态产物与独立 Node 运行均支持 |
| **控制面 & 数据面** | Go 1.24（单二进制内建 HTTP 服务，支持 `role` 拆分） | 统一入口协议适配、鉴权、Lua 限流与配额、Peak-EWMA 调度、熔断、管理面 REST API | 支持 `embedded`（内存 + `miniredis` 零依赖开发）与 `production`（全外置中间件） |
| **关系型存储** | MySQL 8.0 | 租户、API Key（Hash + AES 密文）、多云渠道、倒排路由、模型目录与单价、不可变配额流水、审计日志、告警规则/事件 | `WriteTimeout=0` 全异步解耦；核心配置走事务内维护倒排索引 |
| **高速缓存与原子状态** | Redis 8（5 个内嵌 `//go:embed` Lua 脚本） | L2 缓存、Pub/Sub 全集群失效广播、分布式三维限流、两阶段 `Reserve/Settle/Release`、周期预算翻篇、跨实例熔断同步 | 关键限流与扣费严格在单 Lua RTT 内原子完成，消除并发超刷 |
| **异步审计与账务总线** | Kafka 3.8 KRaft（支持本地磁盘 WAL 自动降级） | 按 `tenant_id` 分区有序消费，批量幂等持久化 `quota_ledger` 与 `usage_logs`，保障上游不阻塞主请求链 | 断连自动写入本地分段 WAL，恢复后续传，保障“零掉账” |
| **观测与告警** | 原生 Prometheus `/metrics` + 告警引擎 | 暴露吞吐/Token/成本/TTFT/熔断指标；定时巡检触发飞书 / 钉钉 / 企业微信 / Webhook 告警 | 支持 `dedupKey` 冷却期防告警风暴 |

---

## 一、项目背景、定位与建设边界

### 1.1. 为什么不能直接使用 Nginx / Kong 等传统 API 网关？

通用 API 网关面向通用微服务 HTTP 流量设计，对一次大模型请求仅能感知为“一次普通 `POST` 调用”和“HTTP 状态码”，在大规模企业 AI 治理场景下存在结构性盲区：

| 维度 | 传统 API 网关（Nginx / Kong / APISIX 原生） | FluxGate 企业模型网关 |
| :--- | :--- | :--- |
| **计量粒度** | 仅按请求次数（QPS/RPM）与字节数统计 | 深入 SSE / JSON 语义解析 `prompt_tokens`、`completion_tokens`、`cached_tokens`、按图/按字符/按秒计费，及断流本地估算兜底 |
| **配额强一致** | 无“请求前估价冻结、流结束后多退少补”原语，高并发长流必然产生 TOCTOU 并发超刷 | 基于 Redis Lua `Reserve / Settle / Release` 两阶段原子记账 + `Reconciler` 孤儿回滚巡检 |
| **流式负载均衡与容灾** | 通常仅基于 Round-Robin 或静态权重，不知晓首字延迟 TTFT 与逐字吐出速度 TPOT | 内建流式感知 **Peak-EWMA + P2C** 拥塞避让算法，首字前自动跨渠道/跨云无感 Failover，首字后严控不乱切流 |
| **多云协议与密钥隔离** | 难以自动将 OpenAI 请求双向互转为 Anthropic Messages 或 Azure Deployment + `api-key` | 内置协议适配器矩阵，业务方只持统一虚拟 `sk-fg-xxx`，外部云厂商 Key AES-256-GCM 密文托管 |

### 1.2. 建设目标与核心价值

| 目标 | 设计说明 | 为企业带来的业务价值 |
| :--- | :--- | :--- |
| **统一接入与协议屏蔽** | 收口 OpenAI Chat、Anthropic `/v1/messages`、Embeddings、Rerank、文生图、语音 TTS/STT 与多云后端 | 业务侧无需因切换微软云/移动云/私有化集群或升级模型而改造业务代码 |
| **上下游密钥隔离与权限受控** | 外部厂商 Key 集中加密托管，下游业务系统仅持有带额度、预算、限流和模型白名单的虚拟 Key | 杜绝云厂商原始 Key 外泄，实现“哪个业务调超了、谁触发的”精确归属 |
| **高并发稳定路由与多云容灾** | L1 硬熔断（`401/402`）+ L2 `429 Retry-After` 退避 + L3 滑动窗口半开探测，叠加集群 Pub/Sub 同步 | 单家云厂商限流、慢节点劣化或额度耗尽时毫秒级隔离切换，保护核心业务 SLA |
| **精细化成本透明与平账审计** | 不可变资金流水账本（Source of Truth）+ 请求全链路排障快照 + 日/月周期预算自动清零 | 财务可分摊、研发可排障、冷热双账本误差严格收敛到 0 |

### 1.3. 建设范围与非建设范围边界

FluxGate 聚焦于**“企业级模型调用治理底座”**，严守平台边界，避免演变为大而全的低代码工作流平台：

| 范围分类 | 包含内容 | 明确边界说明 |
| :--- | :--- | :--- |
| **已交付核心底座（Stage 1 ~ 8B）** | 统一多模态入口（Chat / Messages / Embeddings / Rerank / Images / Audio）、AES 密文托管、虚拟 Key 签发/查看/轮换、三维限流、两阶段配额、日/月预算自动重置、Peak-EWMA+P2C 路由、三级熔断集群同步、多云渠道（Azure/移动云/私有云）、模型目录映射、调用轨迹排障、Prometheus + 告警中心、双主题控制台 | 已形成可独立投入企业生产的完整闭环 |
| **近期重点补齐（Stage 9 规划）** | **独立外部凭证库（`/credentials`）**、**注册模型一站式绑定外部 Key**、**虚拟 Key 模型白名单与有效期前端闭环**、**跨模型 Fallbacks 降级链**、**自定义上游请求头（Extra Headers）与配置版本审计** | 直接对齐 LiteLLM 与行业参考方案的控制面短板，详见[第九章](#九对标行业方案的差距评估与分期迭代路线图stage-9--stage-11) |
| **增强治理范围（Stage 10~11 规划）** | 版本化价格锁与对账视图、部门日报/月报聚合、内容安全脱敏护栏（DLP/PII）、语义 Prompt 缓存、OIDC/RBAC 多级权限、AWS Bedrock/Vertex AI 原生适配器、OpenTelemetry 链路导出 | 挂载于预留扩展点之上，按需逐步启用 |
| **明确不做（Non-Goals）** | 复杂 Agent 画布编排引擎（如 Dify/LangGraph 替代品）、企业知识库/向量库存储系统、C 端充值支付与个人分销返佣体系 | 外部 Agent/RAG 系统统一作为网关下游调用方接入，不混淆系统定位 |

### 1.4. 适用场景与阶段演进

| 阶段 | 典型特征 | 建议部署方式 |
| :--- | :--- | :--- |
| **快速验证 / 小规模试点** | 1~3 个团队验证 AI 能力，希望零中间件成本快速跑通多模型代理与演示 | 使用 FluxGate `embedded` 模式（单进程 + 内存库 + 内嵌 `miniredis`）加 Next.js 控制台 |
| **部门级规模化接入** | 多业务线并行接入、需要微软云/国内公有云/私有算力池混用、控制预算防超支与排查异常 | 使用 FluxGate `production` 模式（MySQL 8.0 + Redis 8 + 本地 WAL 记账） |
| **企业生产级高可用集群** | AI 流量进入核心链路，多副本横向扩展，对审计无丢账、跨副本限流与统一告警有 SLA 红线要求 | 多副本部署（可选开启 `role: gateway` 与 `role: control` 物理隔离）+ Redis 集群 + Kafka 3.8 + Prometheus |

---

## 二、平台总体架构与核心能力

### 2.1. 平台全景架构图

FluxGate 采用经典的 **“控制面（Control Plane）+ 数据面（Data Plane）物理语义分离、本地不可变快照驱动”** 架构：控制面负责配置管理、资源编排与运维排障；数据面完全依托 L1 内存原子快照与 Redis Lua 原语承接线上流量，避免 MySQL 慢查询拖垮推理请求。

```mermaid
flowchart TB
    subgraph Callers["调用方与业务应用"]
        C1["业务系统 / 研发服务"]
        C2["Agent / RAG 应用"]
        C3["Claude Code / CLI 工具"]
    end

    subgraph Ingress["统一接入层 (FluxGate HTTP Server)"]
        I1["OpenAI 协议族: /v1/chat/completions, /v1/embeddings, /v1/rerank"]
        I2["多模态端点: /v1/images/generations, /v1/audio/speech, /transcriptions"]
        I3["Anthropic 原生入口: /v1/messages"]
    end

    subgraph Control["控制面与配置中心 (JWT Admin API + Next.js Console)"]
        CP1["外部凭证池 Credentials & 多云渠道 Channels"]
        CP2["模型目录 Models & 动态定价单价 Pricing"]
        CP3["租户 Tenants · 虚拟密钥 Virtual Keys · 周期预算"]
        CP4["排障回放 Logs · 告警规则 Alerts · 操作审计"]
    end

    subgraph DataPlane["高性能实时数据面 (Data Plane)"]
        DP1["L1+L2 密钥与策略快照校验 (Singleflight + Pub/Sub)"]
        DP2["Redis Lua 三维分布式限流 (In-flight / RPM / TPM)"]
        DP3["Redis Lua 两阶段原子冻结 Reserve & 周期预算翻篇"]
        DP4["Peak-EWMA + P2C 多云路由 & L1/L2/L3 熔断决策"]
        DP5["Protocol Adaptor 协议转换 & 凭据注入 & SSE 流式转发"]
    end

    subgraph Async["异步账务与自愈子系统"]
        AS1["Partitioned Kafka Producer + 本地 WAL 兜底"]
        AS2["Batch Persister 批量幂等落库 quota_ledger / usage_logs"]
        AS3["Orphan Reconciler 定时扫描冻结孤儿账单自愈"]
    end

    subgraph Observability["安全观测与告警中心"]
        OB1["Prometheus /metrics 实时指标暴露"]
        OB2["Alert Engine 巡检与冷却去重"]
        OB3["飞书 / 钉钉 / 企业微信 / Webhook"]
    end

    subgraph Upstreams["异构算力与多云上游资源"]
        UP1["微软云 Azure OpenAI (Deployment + api-key)"]
        UP2["中国移动云 / 国内公有云 MaaS (OpenAI 兼容 + 模型映射)"]
        UP3["企业私有云 vLLM / SGLang GPU 集群"]
        UP4["Anthropic Claude / OpenAI 原生接口"]
    end

    Callers --> Ingress
    Ingress --> DataPlane
    Control -.->|"Redis Pub/Sub 快照失效广播"| DP1
    Control -.->|"MySQL 事务持久化与倒排索引"| Async
    DP5 --> Upstreams
    DP4 -.->|"Breaker Pub/Sub 跨实例状态同步"| DataPlane
    DP5 -->|"Settle / Release + UsageSettledEvent"| Async
    Async --> Observability
    DP4 --> Observability
```

### 2.2. 架构分层职责与关键边界

为了防止概念混淆与职责耦合，平台严格界定以下四组易混淆边界：

| 容易混淆的边界 | FluxGate 的边界定义 | 架构落地方式 |
| :--- | :--- | :--- |
| **控制面 vs 数据面** | 控制面“定规则、管资产”，不进入任何同步推理调用链；数据面“跑流量”，只读内存快照与 Redis。 | 即使 MySQL 短时只读维护，已加载到 `CacheManager` 原子快照中的在线流量仍可继续由 Redis + 数据面稳定服务（支持配置 `Server.Role`: `all` / `gateway` / `control`）。 |
| **策略调度 vs 数据面执行** | 策略调度负责选渠道、算代价、判熔断与决定是否切换；数据面代理层执行 HTTP 收发与 SSE 解析。 | `balancer.Router` 仅输出候选渠道与记录成功/失败信号，不耦合具体协议细节；`adaptor.Adaptor` 只做协议打包与解包。 |
| **外部厂商凭证 vs 内部虚拟密钥** | **外部凭证**是公司向云厂商购买的上游秘钥（禁止出网关）；**虚拟密钥**是平台发给内部应用/用户的 `sk-fg-xxx` 通行证。 | 渠道密码（`channels.api_key_cipher`）与托管密钥（`api_keys.key_cipher`）使用独立 32 字节 AES-256-GCM 主密钥加密；校验侧只认 `key_hash`。 |
| **实时监控 vs 账务对账** | 监控回答“现在稳不稳、延迟多少”，可允许内存近似；账务回答“扣了多少钱、余额平不平”，要求 0 误差与幂等。 | `Observability` 采样与柱状统计与不可变 `quota_ledger`（`UNIQUE KEY uk_req_event`）完全分离，`usage_logs` 支持按流水重算平账。 |

### 2.3. 三类核心数据流向

```mermaid
flowchart LR
    Admin["平台管理员"] -->|"1. 配置流: 管理 REST API (加密写 MySQL + 发布 Pub/Sub 失效信号)"| MySQL[("MySQL 8.0 事实源")]
    MySQL -->|"配置快照加载 / channel_abilities"| Redis[("Redis 8")]
    Redis -.->|"Pub/Sub 实时失效广播"| DataPlane["FluxGate 数据面快照 & Lua 引擎"]

    Biz["业务应用 / CLI"] -->|"2. 请求流: 同步转发 (鉴权 -> 限流 -> Reserve -> 路由 -> SSE)"| DataPlane
    DataPlane -->|"注入云厂商凭据与协议改写"| Cloud["微软云 / 移动云 / 私有云 / Anthropic"]
    Cloud -->|"JSON / SSE 流式响应"| DataPlane
    DataPlane -->|"响应返回"| Biz

    DataPlane -->|"3. 观测与账务流: Settle/Release + 异步投递"| Kafka["Kafka (tenant_id 分区) / 本地 WAL"]
    Kafka -->|"批量幂等写入"| MySQL
    DataPlane -->|"实时指标与熔断状态"| Alert["Prometheus /metrics & 告警引擎"]
```

### 2.4. 技术选型与行业参考架构取舍分析

对照行业常见的 **“Java Spring Boot（控制面）+ APISIX / OpenResty Lua（数据面）+ etcd（配置中心）”** 重型混合栈，FluxGate 选择了 **“Go 1.24 单栈双面架构（支持角色拆分）+ Next.js 管理台”**，取舍对比如下：

| 对比维度 | 传统三栈方案（Java + APISIX/Lua + etcd） | FluxGate 单栈 Go 架构 | 选择原因与权衡结论 |
| :--- | :--- | :--- | :--- |
| **基础设施复杂度** | 必须同时维护 MySQL、Redis、etcd、APISIX、Java 服务、静态前端 6 套异构组件 | 仅需 Go 二进制 + MySQL + Redis（Kafka 可按规模可选开启，开发期支持全内嵌零依赖启动） | 极大幅度降低部署、配置同步一致性 bug 与团队跨语言（Java/Lua）维护门槛 |
| **配置一致性风险** | 需要实现复杂的配置编排器将 MySQL 状态同步刷入 etcd，存在“双库漂移”风险 | MySQL 为唯一配置主库，通过 Redis Pub/Sub 广播 `kind` 失效信号，L1 内存快照毫秒级全集群收敛 | 彻底消除 MySQL 与 etcd 之间的配置同步状态机复杂性 |
| **高并发与 SSE 内存控制** | OpenResty 极高性能，但复杂多协议 JSON/ToolCall 双向状态机用 Lua 编写可读性与单测困难 | Go 原生 Goroutine 模型天然契合数千路长连接 SSE 流式透传，强类型结构体支持完整 `-race` 并发单测 | 在保持 `>1,500 QPS`（内嵌模拟压测）性能的同时，大幅提升协议适配与会计核对代码可靠性 |
| **插件生态动态加载** | APISIX 支持热插拔独立第三方插件较多 | 编译型强类型接口扩展（`Adaptor`, `UsageEventSink`, `LoadBalancer`） | 已在内部契约留好扩展口；未来可通过 Go Hook/接口注册补全 DLP 与缓存插件 |

### 2.5. 核心能力成熟度矩阵

| 能力领域 | 子能力点 | 当前状态 | 源码落点 / 备注 |
| :--- | :--- | :--- | :--- |
| **统一接入** | Chat Completions（非流式 / SSE 流式 / Multimodal Image / Tools / Reasoning） | ✅ 已落地 | [relay.go](file:///d:/antigravity-data/learn/FluxGate/internal/proxy/relay.go) |
| **统一接入** | Anthropic 原生 `/v1/messages`（含 `x-api-key` 与双向 SSE 状态机互转） | ✅ 已落地 | [messages.go](file:///d:/antigravity-data/learn/FluxGate/internal/proxy/messages.go) · [anthropic.go](file:///d:/antigravity-data/learn/FluxGate/internal/adaptor/anthropic.go) |
| **统一接入** | RAG 双接口 `/v1/embeddings` 与 `/v1/rerank` | ✅ 已落地 | [embeddings_rerank.go](file:///d:/antigravity-data/learn/FluxGate/internal/proxy/embeddings_rerank.go) |
| **统一接入** | 生图 `/v1/images/generations`、TTS `/v1/audio/speech`、STT `/v1/audio/transcriptions` | ✅ 已落地 | [multimodal.go](file:///d:/antigravity-data/learn/FluxGate/internal/proxy/multimodal.go) |
| **多云适配** | Azure OpenAI Deployment 协议与 `api-key` / `api-version` 支持 | ✅ 已落地 | [azure_openai.go](file:///d:/antigravity-data/learn/FluxGate/internal/adaptor/azure_openai.go) |
| **多云适配** | 移动云 MaaS / 私有云 vLLM / OpenAI 兼容 + `model_mapping` 别名改写 | ✅ 已落地 | [registry.go](file:///d:/antigravity-data/learn/FluxGate/internal/adaptor/registry.go) |
| **多云适配** | 主动测活 `/test` 与上游模型自动发现合并 `/fetch-models` | ✅ 已落地 | [control/multicloud.go](file:///d:/antigravity-data/learn/FluxGate/internal/control/multicloud.go) |
| **多云适配** | 自定义上游扩展 Header（`extra_headers`）已随凭证/渠道生效；单渠道超时覆盖待 Stage 9B | ✅ 扩展 Header 已落地 · 🚧 超时参数 Stage 9B | [azure_openai.go](file:///d:/antigravity-data/learn/FluxGate/internal/adaptor/azure_openai.go) |
| **密钥与凭证** | 上游密钥加密托管、一键查看/复制；客户端 API Key 托管、查看/复制/轮换 | ✅ 已落地 | [crypto.go](file:///d:/antigravity-data/learn/FluxGate/internal/pkg/crypto/crypto.go) · [control/multicloud.go](file:///d:/antigravity-data/learn/FluxGate/internal/control/multicloud.go) |
| **密钥与凭证** | **独立外部凭证库 `/credentials` 与模型注册一站式绑定外部 Key** | ✅ 已落地（Stage 9A） | [control/credentials.go](file:///d:/antigravity-data/learn/FluxGate/internal/control/credentials.go) · [credentials/page.tsx](file:///d:/antigravity-data/learn/FluxGate/web/src/app/credentials/page.tsx) |
| **密钥与凭证** | **客户端 Key `allowed_models` 白名单、`expires_at` 控制台配置与原地验权** | ✅ 已落地（Stage 9A） | [tenants/page.tsx](file:///d:/antigravity-data/learn/FluxGate/web/src/app/tenants/page.tsx) · [e2e_stage9a_test.go](file:///d:/antigravity-data/learn/FluxGate/internal/server/e2e_stage9a_test.go) |
| **流量治理** | 三维 Redis Lua 限流（并发流 In-flight + $O(1)$ RPM + 延迟回填 TPM） | ✅ 已落地 | [limiter.go](file:///d:/antigravity-data/learn/FluxGate/internal/ratelimit/limiter.go) |
| **流量治理** | 两阶段 `Reserve/Settle/Release` 配额账本 + 崩溃孤儿 `Reconciler` 自愈 | ✅ 已落地 | [manager.go](file:///d:/antigravity-data/learn/FluxGate/internal/quota/manager.go) · [reconciler.go](file:///d:/antigravity-data/learn/FluxGate/internal/quota/reconciler.go) |
| **流量治理** | 租户与 API Key 按日 / 按月周期预算（Lazy Rollover 零开销自动清零） | ✅ 已落地 | [entities.go](file:///d:/antigravity-data/learn/FluxGate/internal/domain/entities.go) |
| **路由与容灾** | 流式感知 Peak-EWMA + P2C 负载均衡、L1/L2/L3 三级语义熔断与集群 Pub/Sub 同步 | ✅ 已落地 | [router.go](file:///d:/antigravity-data/learn/FluxGate/internal/balancer/router.go) |
| **路由与容灾** | **跨模型自动降级链（Cross-Model Fallbacks，如 `gpt-4o → deepseek-v3`）** | 🚧 Stage 9 规划 | 当主模型所有渠道全挂时降级到指定替代模型 |
| **账务与排障** | 分区 Kafka + 本地 WAL 兜底、`usage_logs` 失败轨迹与重试明细回放 | ✅ 已落地 | [pipeline.go](file:///d:/antigravity-data/learn/FluxGate/internal/billing/pipeline.go) · [logs/page.tsx](file:///d:/antigravity-data/learn/FluxGate/web/src/app/logs/page.tsx) |
| **账务与排障** | 价格版本锁定（`price_rule_version_id`）、`estimated` 计量标记、日用量汇总报表导出 | 📋 Stage 10 规划 | 解决历史调价账单溯源与财务出账报表 |
| **监控与安全** | 原生 Prometheus `/metrics` 与飞书/钉钉/企业微信 Webhook 告警中心 | ✅ 已落地 | [metrics.go](file:///d:/antigravity-data/learn/FluxGate/internal/observability/metrics.go) · [engine.go](file:///d:/antigravity-data/learn/FluxGate/internal/alert/engine.go) |
| **监控与安全** | **管理后台操作变更审计表（`audit_logs`）与内容安全 DLP 脱敏护栏 / 语义缓存** | 📋 Stage 10~11 | 对敏感操作（查看/轮换密钥、调价、开关渠道）全留痕 |

---

## 三、核心业务使用与请求执行流程

### 3.1. 企业级上下游接入与密钥治理闭环

在理想的双边治理流程中，**“向外部买算力（入向凭证）”**与**“向内部发额度（出向虚拟 Key）”**通过统一逻辑模型目录衔接：

```mermaid
flowchart LR
    S1["1. 接入外部云凭证或渠道\n(录入 Azure / 移动云 / 私有云 Key\nAES-256-GCM 密文落库并测活)"] --> S2["2. 注册逻辑模型与映射\n(定价单价 · 能力标签 · 上游别名改写\n支持跨云多部署绑定)"]
    S2 --> S3["3. 建立租户与预算规则\n(授信额度 · 分组折扣\n日/月周期自动清零上限)"]
    S3 --> S4["4. 签发业务虚拟 API Key\n(分发 sk-fg-xxx · 限流 RPM/TPM\n模型白名单与有效期)"]
    S4 --> S5["5. 实时观测与排障运营\n(大盘指标 · 全链路 Trace 回放\nWebhook 告警 · 密钥轮换)"]
```

### 3.2. 数据面请求全链路执行时序

```mermaid
sequenceDiagram
    autonumber
    participant Client as "业务应用 / CLI"
    participant Relay as "FluxGate 代理接入层"
    participant Cache as "CacheManager (L1 + Redis)"
    participant RateQuota as "Redis Lua (限流与配额)"
    participant Balancer as "Peak-EWMA + P2C 调度器"
    participant Upstream as "多云上游 (Azure / 移动云 / vLLM / Claude)"
    participant Sink as "Kafka / WAL 异步管线"

    Client->>Relay: POST /v1/chat/completions (Bearer sk-fg-xxx 或 x-api-key)
    Relay->>Cache: 校验 API Key 哈希 & 租户状态 & 模型权限白名单
    Cache-->>Relay: 返回 APIKey 与 Tenant 信息
    Relay->>RateQuota: ratelimit_acquire.lua (校验并占位 In-flight / RPM / TPM)
    alt 超过并发或 RPM/TPM 阈值
        RateQuota-->>Relay: 返回 reject_reason + Retry-After
        Relay-->>Client: HTTP 429 rate_limit_exceeded
    end
    Relay->>Relay: 估算请求 Prompt Token + 预估 MaxTokens -> 预算微配额
    Relay->>RateQuota: quota_reserve.lua (懒翻篇重置周期预算并原子冻结)
    alt 租户总额度或周期预算不足
        RateQuota-->>Relay: INSUFFICIENT_QUOTA
        Relay-->>Relay: 释放 In-flight
        Relay-->>Client: HTTP 402 insufficient_quota
    end

    loop 同模型多渠道透明容灾重试 (首字输出前)
        Relay->>Balancer: SelectChannel(tierGroup, model, excluded)
        Balancer-->>Relay: 返回 P2C 最低负载/最低延迟最优渠道
        Relay->>Relay: 解密渠道 Key 并通过 Adaptor 重写 URL/Header/Body
        Relay->>Upstream: 发起上游推理请求 (注入 Authorization / api-key / x-api-key)
        alt 上游返回 401/402/429/5xx 或连接失败 (尚未向客户端写首包)
            Upstream-->>Relay: 错误响应
            Relay->>Balancer: ReportFailure (L1 硬熔断 / L2 冷却 / L3 滑窗计数 + 集群广播)
        else 正常建立响应
            Upstream-->>Relay: 首字节 / SSE 首分片到达 (记录 TTFT)
        end
    end

    alt 流式响应 (stream=true)
        loop 按块转发 SSE Chunks
            Upstream-->>Relay: data chunk (或 Anthropic 事件反向重编码为 OpenAI)
            Relay-->>Client: 实时 flush 给客户端
        end
    else 非流式响应
        Upstream-->>Relay: 完整 JSON 响应
        Relay-->>Client: 统一响应返回客户端
    end

    Relay->>Balancer: ReleaseInflight + ReportSuccess(ttftMs, tpotMs)
    Relay->>RateQuota: ratelimit_complete.lua (退还预估多余 TPM)
    Relay->>RateQuota: quota_settle.lua (按真实 usage 多退少补结算)
    Relay->>Sink: Publish(UsageSettledEvent 包含请求摘要与 attempts 重试轨迹)
    Sink-->>Relay: 内存环形队列立刻返回
```

### 3.3. 非流式与流式（SSE）分支深度设计

| 处理环节 | 非流式请求（`stream=false`） | 流式请求（`stream=true` / SSE） |
| :--- | :--- | :--- |
| **超时控制** | 全局单次或路由尝试级 HTTP 请求控制 | Server 配置 `WriteTimeout=0`，避免底层 HTTP Server 在长回答中途强行掐断长连接；仅关注上游首响应与读取健康 |
| **故障转移（Failover）** | 只要上游失败且未写回客户端，可排除当前渠道并继续向同模型其他渠道无感重试 | **严格区分首包边界**：首字返回前可自动切换其他渠道无感重试；一旦向客户端吐出第一个有效内容分片，严禁中途拼装切换，防止语义错乱 |
| **Token 计量精度** | 直接提取上游响应 `usage`（含 `cached_tokens` 折算） | `OpenAIAdaptor` 自动注入 `stream_options.include_usage=true` 获取末尾精准账单；`AnthropicAdaptor` 累加 `message_start` 与 `message_delta` 用量 |
| **客户端中途断流（499）** | 客户端断开时释放预扣配额，标记 `client_canceled` | 若已吐出 `N` 个分片但上游尚未返回最终 `usage`，按已转发文本长度/已发送 chunk 估算实际产出 Token，立即 `Settle` 已耗部分并退回剩余预冻金额，避免白嫖或漏扣 |

---

## 四、关键技术机制深度设计

### 4.1. 多入口协议与多云适配层

FluxGate 在 `internal/adaptor` 与 `internal/proxy` 中实现了完整协议适配矩阵：
1. **统一入口协议**：
   - `POST /v1/chat/completions`（兼容纯文本、多模态图生文 `[]ContentPart`、Tool Calling `tools`/`tool_choice`/`tool_calls`、DeepSeek/R1 `reasoning_content`）。
   - `POST /v1/messages`（兼容 Claude Code CLI、Anthropic SDK，`x-api-key` 认证，内部统一转为中间表示后再双向路由到原生 Anthropic 或 OpenAI/Azure/私有云频道，流式状态机精确映射 `message_start` / `content_block_delta` / `message_delta` / `message_stop`）。
   - `POST /v1/embeddings` 与 `POST /v1/rerank`（支撑企业知识库 RAG 向量化与文档精排）。
   - `POST /v1/images/generations`、`POST /v1/audio/speech`、`POST /v1/audio/transcriptions`（文生图与语音合成/转写）。
2. **多云上游协议与地址/鉴权统一构建**（[azure_openai.go](file:///d:/antigravity-data/learn/FluxGate/internal/adaptor/azure_openai.go)）：
   - `BuildUpstreamURL` 根据渠道 `provider_type` 自动拼接目标地址，并自动折叠业务误填末尾 `/v1` 导致的 `/v1/v1/...` 重复前缀问题；
   - 当 `provider_type == "azure_openai"` 时，结合渠道 `model_mapping` 把标准模型名转为 Deployment ID，生成 `{base}/openai/deployments/{deployment}/{op}?api-version={api_version}`，并自动通过 `api-key` 请求头鉴权。

### 4.2. 流式感知 Peak-EWMA + P2C 负载均衡与三级语义熔断

针对大模型响应慢、首字耗时差异巨大的特点，[router.go](file:///d:/antigravity-data/learn/FluxGate/internal/balancer/router.go) 对同一 `tier_group + model` 的最高可用优先级组（Priority Tier）使用 **Power of Two Choices (P2C)** 随机抽取 2 个健康候选渠道，选取代价更低者承接请求：

$$\text{CostScore} = \frac{(\text{EWMA\_TTFT} + 20.0 \times \text{EWMA\_TPOT}) \times (1 + \text{Inflight})}{\max(\text{Weight}, 1)}$$

同时配合基于 HTTP 语义与首字异常的 **三级状态机**（状态变更通过 Redis `fg:breaker:ch:{id}` 与 Pub/Sub `fg:pubsub:breaker` 实时同步到全集群副本，支持冷启动水合）：
- **L1 硬熔断（`hard_tripped`）**：上游返回 `401 Unauthorized` / `402 Payment Required` / `403`，立即跨节点标记禁用并更新 `channel_abilities` 倒排索引，必须由管理员复位或更新有效密钥恢复。
- **L2 限流退避（`cooling_429`）**：上游返回 `429 Too Many Requests`，优先读取 `Retry-After` 响应头进入精准冷却退避期，到期自动恢复。
- **L3 滑动窗口熔断与半开探测（`open` -> `half_open` -> `closed`）**：上游 `5xx` 连续失败或发生严重慢 TTFT 劣化时打开熔断窗口，冷却期后进入 `half_open` 放行单次探测请求，成功则回闭恢复流量。

### 4.3. 三维分布式限流与两阶段原子配额账本

全部由 `scripts/lua` 中 `//go:embed` 嵌入的 5 个 Redis Lua 脚本原子执行：
1. **三维并发限流**（`ratelimit_acquire.lua` / `ratelimit_complete.lua`）：
   - **In-flight 并发流数上限**：防止长耗时 SSE 请求占满连接池；
   - **$O(1)$ 加权滑动窗口 RPM**：使用上一分钟桶按当前秒占比折算，平滑跨分钟临界突刺；
   - **延迟回填令牌桶 TPM**：请求前按 `EstimatePromptTokens` 预占消耗，完成后根据实得总 Token 动态补回差值，防止大模型高输出突破供应商 TPM 红线。
2. **两阶段原子配额账本与周期预算自动重置**（`quota_reserve.lua` / `quota_settle.lua` / `quota_release.lua`）：
   - **Lazy Rollover（惰性翻篇）**：账本哈希记录上次周期窗口标识 `YYYYMMDD` / `YYYYMM`，仅当请求跨日或跨月命中该租户/Key 时，直接在同一次 Lua `Reserve` 中原子清零当期消费，**无需部署后台零点扫表 Cron 任务，彻底避免零点大并发锁表风暴**；
   - **崩溃孤儿自愈（`Reconciler`）**：后台巡检已超时未决的 `resv` 冻结记录，核查 MySQL `usage_logs` 是否已有落库记录——**已落库则按实际消耗补调 `Settle`，未落库（网关崩溃遗留）则调用 `Release` 全额退回可用余额**。

### 4.4. 分区有序异步记账与压测实证结论

数据面结算后将 `UsageSettledEvent` 推入 [pipeline.go](file:///d:/antigravity-data/learn/FluxGate/internal/billing/pipeline.go)：优先按 `tenant_id` 取模分区发送 Kafka，保障同一租户流水有序；若 Kafka 不可用或未配置则透明切换本地分段 WAL（[wal.go](file:///d:/antigravity-data/learn/FluxGate/internal/billing/wal.go)）与内存批处理，并通过 `UNIQUE KEY uk_req_event (request_id, event_type)` 确保即使重放消费也不重复入账。

基于 `cmd/bench-suite` 的真实 HTTP/SSE + Redis Lua 全链路压测结论（详参 [benchmark-report.md](file:///d:/antigravity-data/learn/FluxGate/docs/benchmark-report.md)）：
- **实验 A1（200 并发 2,000 次抢额扣费）**：传统先查后扣方案超刷 `65` 次导致严重负余额 `-2275 mq`；FluxGate 严格放行 `100 / 100` 次，**超刷率为 `0%`**，在途冻结归零，冷热双账本误差 `0 mq`。
- **实验 A2（200 并发高并发吞吐）**：在全链开启缓存鉴权 + 三维 Lua 限流 + 两阶段配额 + 路由 + 分区批处理的条件下，即使基于内嵌 Go `miniredis` 仍达 **1,506.8 QPS**，较同步 SQL 行锁基线（`555.8 QPS`）提升 **2.71 倍**。
- **实验 B（慢节点 `600ms` + `40%` 概率 `429` 混合故障）**：静态随机路由成功率为 `83.7%`；FluxGate 实现 **100.0%（300/300）请求成功**，慢节点命中率压降至 **3.0%**，**全局 P95 TTFT 下降 97.4%**（从 `610.5ms` 降至 `16.0ms`）。
- **实验 C（100 条在途流崩溃 `Reconciler` 自愈）**：`100 / 100` 孤儿冻结单全部精确回收（20 条按实补结 + 80 条全额退回），恢复后 Redis 与 DB 余额 **0 误差完全平账**。

---

## 五、前端管理台设计（双主题 Web Console）

### 5.1. 页面架构清单

管理台基于 Next.js 15 App Router 构建，支持亮色（默认）与暗黑无缝切换（`ThemeProvider`），目前已交付 7 个核心业务页面（含 `/login` 共 8 个用户视图），并规划 Stage 9~10 补齐 3 个治理页面：

| 路由 / 页面 | 状态 | 核心能力与交互要点 |
| :--- | :--- | :--- |
| `/dashboard`（可观测大盘） | ✅ 已落地 | 请求量、Token 吞吐、已结算费用、TTFT P50/P95/P99 分位趋势、多渠道分流占比、近期流水表及一键演示拓扑初始化 |
| `/logs`（调用日志与排障） | ✅ 已落地 | 多条件筛选（租户/渠道/状态类/模型/RequestID）、右侧**全链路轨迹排障抽屉**（显示脱敏摘要、故障转移 `attempts` 轨迹与耗时详情） |
| `/alerts`（监控与告警中心） | ✅ 已落地 | 规则 CRUD（`breaker_open` / `error_rate` / `budget_threshold`）、冷却时长配置、测试推送、一键巡检与事件日志 |
| `/channels`（多云渠道与熔断） | ✅ 已落地 | 按云厂商筛选、Azure/移动云/私有云接入模板、可视化 `model_mapping` 编辑器、实时 EWMA/P2C 评分、行内**测活**/**同步模型**/**复制/查看密钥** |
| `/models`（模型管理中心） | ✅ 已落地 | 模型目录元数据、能力标签、微配额单价配置、逻辑名 → 上游名跨云绑定状态全景、一键**绑定到云渠道** |
| `/tenants`（租户与配额账本） | ✅ 已落地 | 实时对照 Redis 热余额与预冻结 vs DB 账本、租户/Key 日月周期预算配置、签发/复制/查看/轮换虚拟 Key、不可变流水与审计页签 |
| `/playground`（流式演练场） | ✅ 已落地 | 统一调试 Chat（含推理思考链/Tool Calls）、Anthropic `/v1/messages`、Embeddings、Rerank、文生图、语音 TTS/STT 并实时回传遥测耗时与费用 |
| `/credentials`（**外部凭证库**） | ✅ 已落地（Stage 9A） | **集中管理云厂商外部 API Key / Base URL / 扩展 Header，展示引用渠道与模型，支持单处更新全局同步、测活与复制** |
| `/reports`（**成本账单与导出**） | 📋 Stage 10 | 按部门、应用、模型、云厂商汇总日报/月报与微配额对账明细，支持 CSV/JSON 财务导出 |
| `/audit`（**安全与变更审计**） | 📋 Stage 10 | 记录登录、查看/轮换密钥、渠道配置修改、预算调整、调价等管理行为 Before/After 快照 |

### 5.2. 交互体验与安全原则
1. **明文高敏操作明确可控**：上游厂商密钥和新建/托管虚拟 Key 支持管理员显式点击「查看 / 复制」，不直接在常规表格裸露全量明文；所有本地非 HTTPS 环境均通过 `copyToClipboard` 降级保证一键复制可靠性。
2. **危险操作明确提示与可回退**：对停用渠道、删除模型定价、轮换虚拟密钥提供清晰反馈（如轮换即时作废旧 Key）；Stage 10 将全面补充敏感动作操作审计记录与二次确认弹窗。
3. **排障优先视图**：从大盘表格、调用日志或模型目录均可快捷定位 `request_id`、`channel_id` 与上游返回报错摘要。

---

## 六、核心数据模型与存储设计

### 6.1. MySQL 8.0 核心数据表总览

#### A. 已投产运行表（Migrations `001` ~ `008` 共 10 张表）
| 表名 | 职责描述 | 核心字段与索引要点 |
| :--- | :--- | :--- |
| `provider_credentials` | 独立外部云厂商凭证池（Stage 9A） | `id`, `name`, `vendor`, `provider_type`, `region`, `base_url`, `api_version`, `api_key_cipher`, `key_masked`, `extra_headers (JSON)`, `status`, `remark`；变更自动同步关联渠道 |
| `tenants` | 企业租户/部门工作空间 | `id`, `name`, `tier_group`, `status`, `total_quota`, `used_quota`, `rpm_limit`, `tpm_limit`, `max_inflight`, `budget_period`, `budget_limit_quota`, `budget_used_quota`, `budget_period_key`；索引 `idx_tier_status` |
| `api_keys` | 业务应用访问凭据 | `id`, `tenant_id`, `name`, `key_prefix`, `key_hash (UNIQUE)`, `key_cipher (AES-GCM 托管)`, `status`, `quota_limit`, `used_quota`, `allowed_models (JSON)`, `rpm/tpm/inflight`, `budget_*`, `expires_at`；索引 `uk_key_hash`, `idx_tenant_id` |
| `channels` | 多云上游渠道接入 | `id`, `credential_id` (`idx_channels_credential_id`), `name`, `vendor` (`azure`/`cmcc`/`private`/`openai`...), `region`, `api_version`, `provider_type` (`openai`/`azure_openai`/`anthropic`/`mock`), `base_url`, `api_key_cipher`, `models (JSON)`, `model_mapping (JSON)`, `tier_groups (JSON)`, `priority`, `weight`, `status`, `trip_reason` |
| `channel_abilities` | 渠道能力倒排路由表 | `tier_group`, `model`, `channel_id`, `enabled`, `priority`, `weight`；唯一索引 `uk_group_model_channel`, 覆盖索引 `idx_route_lookup (tier_group, model, enabled, priority DESC)`，事务内随渠道自动同步 |
| `quota_ledger` | **不可变资金流水账本（唯一事实源）** | `request_id`, `tenant_id`, `api_key_id`, `event_type` (`1:消费结算 2:授信充值 3:对账冲正`), `delta_quota`, `prompt_tokens`, `completion_tokens`；唯一防重索引 `uk_req_event (request_id, event_type)` |
| `usage_logs` | 全链路请求可观测与排障审计表 | `request_id (UNIQUE)`, `tenant_id`, `api_key_id`, `endpoint`, `channel_id`, `provider_type`, `requested_model`, `actual_model`, `is_stream`, `status_code`, `prompt_tokens`, `completion_tokens`, `reserved_quota`, `cost_quota`, `ttft_ms`, `total_latency_ms`, `retry_count`, `finish_status`, `error_code`, `error_detail`, `request_summary`, `response_summary`, `attempts_json (JSON)`；索引 `idx_created_at`, `idx_tenant_created`, `idx_channel_created` |
| `model_pricings` | 模型目录元数据与动态计费字典 | `model (UNIQUE)`, `model_type` (`chat`/`embedding`/`rerank`/`image`/`audio_tts`/`audio_stt`), `display_name`, `provider_owner`, `context_window`, `capabilities`, `description`, `input_micro_per_1k`, `output_micro_per_1k`, `cached_input_micro_1k`, `per_call_micro`, `status` |
| `alert_rules` | 主动监控告警规则表 | `name`, `rule_type` (`breaker_open`/`error_rate`/`budget_threshold`), `threshold_value`, `cooldown_sec`, `webhook_type` (`feishu`/`dingtalk`/`wecom`/`generic`), `webhook_url`, `enabled` |
| `alert_events` | 告警触发历史日志表 | `rule_id`, `rule_name`, `rule_type`, `severity`, `dedup_key`, `title`, `message`, `webhook_status`, `webhook_error`；索引 `idx_alert_created` |

#### B. 规划新增表（Stage 9B ~ 10）
| 规划表名 | 归属阶段 | 用途与关键设计字段 |
| :--- | :--- | :--- |
| `model_fallbacks` | Stage 9B | 跨模型自动降级规则：`source_model`, `target_models (JSON 有序降级链)`, `trigger_policy` (`on_error`/`on_rate_limit`/`context_overflow`), `priority`, `enabled` |
| `admin_audit_logs` | Stage 10 | 管理操作审计留痕：`id`, `actor`, `action`, `resource_type`, `resource_id`, `before_json`, `after_json`, `client_ip`, `created_at` |
| `usage_daily` | Stage 10 | 日维度聚合成本报表表：`stat_date`, `tenant_id`, `api_key_id`, `model`, `channel_id`, `req_count`, `success_count`, `total_tokens`, `total_cost_quota`, `p95_ttft_ms` |

### 6.2. Redis Key 命名空间与用途清单

> 所有租户热点 Key 均使用 Hash Tag `{t:<tid>}`，确保同一租户的限流与配额脚本在 Redis Cluster 模式下路由到相同 Slot 保证原子执行：

| Key / Channel 模式 | 存储结构 | 用途说明 |
| :--- | :--- | :--- |
| `fg:cache:apikey:{keyHash}` | String (JSON) | API Key 鉴权热缓存，变更或轮换时主动 `DEL` 并广播失效 |
| `fg:cache:tenant:{id}` | String (JSON) | 租户配置与分组缓存 |
| `fg:pubsub:invalidate` | Pub/Sub 频道 | 广播 `apikey` / `tenant` / `routes` / `pricings` 缓存失效消息到所有节点 |
| `fg:q:{t:<tid>}:acct` | Hash | 租户可用余额 `avail`、预冻 `frozen`、已结 `used` 与周期预算计数器 |
| `fg:q:{t:<tid>}:key:{kid}` | Hash | API Key 独立子额度及周期预算追踪（含 `bused` / `bwin`） |
| `fg:q:{t:<tid>}:resv:{reqID}` | Hash | 单次请求冻结凭证，供正常结清或崩溃巡检回滚 |
| `fg:q:{t:<tid>}:inflight` | ZSet | 冻结时间戳有序集，支撑 `Reconciler` `O(log N)` 扫描超时孤儿订单 |
| `fg:q:active_tenants` | Set | 活跃存在在途冻结账单的租户 ID 集合 |
| `fg:rl:{t:<tid>}:t_inf` / `:k:{kid}:inf` | String | 租户与 Key 级并发流数计数器 |
| `fg:rl:{t:<tid>}:t_tpm` / `:k:{kid}:tpm` | Hash | 延迟回填型令牌桶（TPM） |
| `fg:rl:{t:<tid>}:t_rpm:{min}` / `:k:{kid}:rpm:{min}` | String | 分钟滑窗 RPM 桶（自动过期） |
| `fg:breaker:ch:{channelID}` | String (JSON) | 跨实例共享的渠道熔断状态与恢复截止时间戳 |
| `fg:pubsub:breaker` | Pub/Sub 频道 | 熔断状态变更跨节点实时同步广播 |
| `fg:alert:dedup:{dedupKey}` | String (NX+EX) | 告警规则冷却期分布式去重锁 |
| `fg:idem:{reqID}` *(Stage 10 规划)* | String (NX+EX) | 可选客户端幂等键缓存，防止业务重复提交导致的二次计费 |

### 6.3. 计费精确性与可追溯演进设计（Stage 10）
1. **调价不失真**：当前每次调用直接绑定生效的 `ModelPricing` 费率写入结算额；Stage 10 将在 `usage_logs` 中追加 `price_rule_id / updated_at` 快照与 `estimated`（标记是否经过估算）字段，并保留 `model_pricing_revisions` 历史定价快照表。
2. **多币种内部换算单位固定化**：全系统内部账本统一使用整数微配额 `micro_quota`（`1 USD = 500,000 micro_quota`），完全规避浮点数精度丢失误差。

---

## 七、接口能力总览

### 7.1. 数据面统一对外接口（`/v1/*`）

> 鉴权方式：同时支持 `Authorization: Bearer sk-fg-...` 与 `x-api-key: sk-fg-...`

| 方法与路径 | 说明 | 核心协议特性 |
| :--- | :--- | :--- |
| `GET /v1/models` | 查询当前租户与 API Key 允许访问的可用模型列表 | 自动过滤 `tier_groups` 与 `allowed_models` 白名单 |
| `POST /v1/chat/completions` | 统一文本与多模态对话接口 | 非流式 / SSE 流式、Vision、Tools、Reasoning 思考流、透传重试 |
| `POST /v1/messages` | Anthropic Messages 原生兼容入口 | Claude Code CLI 与 Anthropic SDK 零改造直连 |
| `POST /v1/embeddings` | 文本向量生成接口 | 兼容单文本/数组输入，支持 Azure Deployment 路径映射 |
| `POST /v1/rerank` | 文档重排序接口 | 兼容 Cohere / BGE Rerank 协议 |
| `POST /v1/images/generations` | 文本生图接口 | 按张/高清分辨率倍乘计费，透传 URL/Base64 |
| `POST /v1/audio/speech` | 语音合成（TTS） | 流式二进制音频（MP3/WAV 等）透传与按字符计费 |
| `POST /v1/audio/transcriptions` | 语音转文字（STT） | 有界 Multipart 文件解析与按秒计费 |

### 7.2. 控制面管理接口（`/api/admin/*`）

> 登录端点 `POST /api/admin/auth/login` 签发 HS256 JWT，其余全部管理端点通过 `Authorization: Bearer <jwt>` 鉴权。

| 接口分组 | 已落地端点 | Stage 9 规划扩展端点 |
| :--- | :--- | :--- |
| **租户与虚拟密钥** | `GET/POST /api/admin/tenants`, `PATCH /api/admin/tenants/{id}`, `POST /api/admin/tenants/{id}/grant`<br>`GET/POST /api/admin/api-keys`, `PATCH/DELETE /api/admin/api-keys/{id}`, `POST /api/admin/api-keys/{id}/reveal`, `POST /api/admin/api-keys/{id}/rotate`, `POST /api/admin/api-keys/{id}/test-access`（原地验权） | — |
| **外部凭证与渠道** | `GET/POST /api/admin/credentials`, `PATCH/DELETE /api/admin/credentials/{id}`, `POST /api/admin/credentials/{id}/reveal`, `POST /api/admin/credentials/{id}/test`<br>`GET/POST /api/admin/channels`, `PATCH/DELETE /api/admin/channels/{id}`, `GET /api/admin/channels/runtime-stats`<br>`POST /api/admin/channels/{id}/reset-breaker`, `POST /api/admin/channels/{id}/reveal-key`, `POST /api/admin/channels/{id}/test`, `POST /api/admin/channels/{id}/fetch-models` | — |
| **模型目录与定价** | `GET /api/admin/models`（聚合目录、定价与跨云实时绑定）<br>`POST /api/admin/models/register`（模型注册并一站式绑定外部凭证与渠道）<br>`GET/POST /api/admin/pricings`, `DELETE /api/admin/pricings/{id}` | `GET/POST/DELETE /api/admin/fallbacks`（Stage 9B 跨模型降级规则） |
| **观测、账本与告警** | `GET /api/admin/logs`, `GET /api/admin/logs/{request_id}`, `GET /api/admin/ledger`, `GET /api/admin/metrics/overview`<br>`GET/POST /api/admin/alerts/rules`, `DELETE /api/admin/alerts/rules/{id}`, `POST /api/admin/alerts/rules/{id}/test`, `POST /api/admin/alerts/evaluate`, `GET /api/admin/alerts/events` | `GET /api/admin/reports/usage`（日/月部门成本与导出）<br>`GET /api/admin/audit-logs`（管理操作审计查询） |

### 7.3. 运维探针与指标接口
- `GET /healthz`：存活探针，返回版本、`mode`、`role` 与 Kafka 状态。
- `GET /readyz`：就绪探针，检查 Lua 脚本嵌入完整性及 Redis `PING`。
- `GET /metrics`：标准 Prometheus exposition 格式，包含 `fluxgate_requests_total`、`fluxgate_tokens_total`、`fluxgate_cost_micro_quota_total`、`fluxgate_failover_retries_total`、`fluxgate_rejections_total`、`fluxgate_alerts_fired_total`、`fluxgate_ttft_milliseconds`、`fluxgate_request_duration_milliseconds` 以及各渠道 `fluxgate_channel_inflight` / `fluxgate_channel_ewma_ttft_ms` / `fluxgate_channel_ewma_tpot_ms` / `fluxgate_channel_healthy` / `fluxgate_channel_breaker_state`。

---

## 八、安全治理、观测告警、部署高可用与风险矩阵

### 8.1. 安全治理五维度
1. **身份与授权隔离**：所有调用方持有独立 `sk-fg-xxxx` 虚拟 Key；上游云厂商密钥由管理员统一配置入库并以 **32-byte AES-256-GCM + 随机 12-byte Nonce** 加密存库。
2. **密钥托管与轮换规范**：`api_keys` 已支持 `key_cipher` 加密托管以便管理员复核复制，并配套 `rotate` 一键轮换；**后续 Stage 10 强约束**：所有 `reveal`、`rotate` 与 `channel/credential reveal-key` 调用必须在 `admin_audit_logs` 强制记录操作者、时间戳与来源 IP。
3. **日志与数据脱敏边界**：`usage_logs` 仅落盘脱敏短摘要（通过 `domain.SanitizeTraceText` 裁剪并过滤敏感片段）与故障轨迹，不保留无界原始长文 Prompt/Completion 正文。
4. **成本安全与防超刷**：租户总额度 + Key 子配额 + 日/月周期预算三层硬墙 + Redis Lua 原子锁。
5. **模型内容防线（Stage 11 规划）**：通过 `ContentGuardrail` Hook 接入 PII 识别、关键词过滤与 Prompt 注入检测。

### 8.2. 生产高可用与故障应对矩阵

| 核心风险 | 表现与危害 | FluxGate 工程化应对机制 |
| :--- | :--- | :--- |
| **高并发瞬时超刷** | 百级并发下余额检查后同时放行，账户被扣为负值 | 严格依赖 Redis Lua `Reserve` 单次 RTT 原子扣减，压测实证超刷率为 0 |
| **流式中途进程崩溃或客户端断连** | 冻结额度永久挂起卡死可用余额，或大流量输出被逃费 | `Reconciler` 定时回收 `inflight` 集合中超时 `resv` 单据；499 断流分支按估算实际输出立刻结算 |
| **控制面配置更改跨节点不一致** | A 节点改了停用或新 Key，B 节点仍命中旧本地缓存 | 控制面任何变更立即发 `fg:pubsub:invalidate`，并辅以本地缓存 TTL 保底 |
| **云厂商账号封禁 / 欠费 / 局部抖动** | 大量请求反复打入已失效或 429 限流节点，拉爆全局错误率 | L1 `401/402` 瞬时全集群摘除、L2 按 `Retry-After` 退避、L3 滑窗探测、Peak-EWMA 自动绕行慢节点 |
| **Kafka 异步总线短暂抖动或重启** | 记账事件丢失或主请求池被写队列拖死 | 主代理绝对不等待 Kafka 落盘；Kafka 失败自动降级本地分段 WAL 文件并在重启/恢复后异步追平 |
| **单表调用流水无限制膨胀** | 百万级调用后统计大盘变慢、磁盘写满 | 当前已对 `(created_at)`、`(tenant_id, created_at)` 建索引并将聚合抽样限高 5,000 行；Stage 10 增加 `usage_daily` 汇总与冷归档 |

---

## 九、对标行业方案的差距评估与分期迭代路线图（Stage 9 ~ Stage 11）

对照前述两篇《企业模型网关平台建设（技术）方案》以及业界标杆 **LiteLLM Proxy**，梳理出当前 FluxGate 需重点补齐的 **10 项差距** 与对应的分期演进路线：

### 9.1. 对标差距总表

| 编号 | 差距领域 | 行业参考标准（LiteLLM / 飞书方案） | FluxGate 当前现状 | 补齐策略与优先级 |
| :--- | :--- | :--- | :--- | :--- |
| **G1** | **外部凭证池独立管理（`/credentials`）** | 外部云厂商 API Key 作为独立一级实体集中管理，支持多模型/多渠道复用、一键更换与引用计数 | 新增 `provider_credentials` + `/credentials` 页面与密钥同步联动 | ✅ **Stage 9A 已落地** |
| **G2** | **模型注册一站式绑定外部 Key** | `Add Model` 表单可同步选择或当场创建外部 Key 并绑定上游部署名，一步即可调通 | `POST /api/admin/models/register` 与 `/models` 四模式注册弹窗已闭环 | ✅ **Stage 9A 已落地** |
| **G3** | **虚拟 Key 白名单与有效期前端闭环** | 签发 Key 时直接勾选可访问的模型/模型组并配置到期日，支持原地权限预览 | `/tenants` 已补齐白名单芯片、到期预设与「验权」弹窗 | ✅ **Stage 9A 已落地** |
| **G4** | **跨模型自动降级（Fallbacks）** | 支持配置跨模型降级链（如主模型全挂后降级到替代模型，或超上下文长度自动切长窗模型） | 仅支持“同模型跨渠道”重试，无法配置 `gpt-4o → deepseek-v3` 跨模型兜底 | 🟠 **Stage 9B** |
| **G5** | **自定义请求头与单渠道超时** | 凭证/渠道支持自定义扩展 Headers（如移动云/专有云必填租户标识）和模型粒度超时参数 | **`extra_headers` 已随 Stage 9A 凭证库落地**；单渠道超时覆盖待 Stage 9B | 🟠 **部分落地 / 9B** |
| **G6** | **管理操作变更审计日志（`audit_logs`）** | 谁在何时查看/轮换了 Key、修改了预算、调了单价或停用了渠道，均有 Before/After 审计表可查 | 当前仅审计业务请求日志 `usage_logs`，缺少管理员后台操作审计表 | 🟠 **Stage 10** |
| **G7** | **价格版本锁定与对账报表（`usage_daily`）** | 调用记录绑定 `price_rule_version_id`、`estimated` 标记与 `billing_status`；支持按部门/应用导出日报月报 | 实时读取当前单价结算，调价后缺乏历史版本溯源表与专门的成本财务导出页面 | 🟡 **Stage 10** |
| **G8** | **配置灰度发布与 YAML 声明式导入导出** | 路由与定价配置支持版本号管理、一键导出/导入以及发布前影响范围预览或快速回滚 | 变更即时生效全集群，缺少配置快照对比、一键回滚和声明式导入导出 | 🟡 **Stage 10** |
| **G9** | **内容安全护栏与 PII 脱敏中间件** | 请求前后 Hook 识别手机号/身份证/AK 等敏感信息，支持自动打码或拦截并返回合规错误 | 仅在日志存储层做短文本摘要清洗，未在发往外部云端请求前拦截或打码敏感正文 | 🟡 **Stage 11** |
| **G10** | **语义缓存、企业 SSO（OIDC）与多云签名扩展** | Redis/向量语义缓存命中降本；OIDC 对接内部 SSO 与多角色分权；原生支持 Bedrock/Vertex/MCP 治理 | 暂无语义缓存；管理员仅单角色静态账号登录；Bedrock/Vertex 与 MCP 尚在远期路线图 | 📋 **Stage 11+** |

### 9.2. 分期迭代实施路线

| 迭代阶段 | 主题目标 | 核心交付清单 | 验收里程碑 |
| :--- | :--- | :--- | :--- |
| **Stage 9A** *(✅ 已落地)* | **外部凭证池 + 一站式绑 Key 注册模型 + 下游 Key 权限闭环** | 1. 新增 `provider_credentials` 表、`extra_headers` 注入及 `/api/admin/credentials*` + `/credentials` 页面（外部 Key 集中保管、查看/复制、测活、关联统计、删除保护）；<br>2. 改造 `/models`「注册模型」为**“模型目录 + 单价 + 绑定外部凭证（或现场填外部 Key）+ 映射名”**一体化工作流；<br>3. `/tenants` 补齐虚拟 Key 模型白名单 `allowed_models`、过期时间 `expires_at` 配置与「验权」能力。 | 见专题设计 [stage9a-credentials-model-binding.md](file:///d:/antigravity-data/learn/FluxGate/docs/stage9a-credentials-model-binding.md) 与 E2E 测试全通过 |
| **Stage 9B** *(下一迭代)* | **跨模型 Fallbacks 与单渠道超时覆盖** | 1. `model_fallbacks` 配置与代理层同模型耗尽后跨模型自动切换（记录清晰 fallback 轨迹）；<br>2. 单渠道/单模型级别的请求与首字超时自定义覆盖。 | 模拟主模型全渠道 `503` 熔断时，请求无感切换备用模型返回 `200`，并在 `/logs` 抽屉展示完整降级链路 |
| **Stage 10** | **操作审计、价格版本快照与成本报表中心** | 1. `admin_audit_logs` + `/audit` 页面，强制记录密钥查看/轮换与策略配置变更；<br>2. 价格版本锁定（`price_rule_version_id`）+ `estimated` 标记 + `usage_daily` 异步日汇总与 `/reports` 成本导出页；<br>3. 渠道/模型/定价配置 JSON/YAML 导出与导入工具。 | 任何密钥查看操作均有明确 Before/After 审计记录；调价后历史重算无偏差；支持一键导出当月部门/模型成本账单 CSV |
| **Stage 11** | **内容安全护栏、语义缓存与企业 IAM/云生态扩展** | 1. 接入 `ContentGuardrail` 前置敏感信息脱敏与注入阻断（DLP/PII）；<br>2. Redis Exact & Semantic Prompt Cache；<br>3. 企业 OIDC 单点登录与租户管理员/财务/审计多角色 RBAC；<br>4. 按需补充 AWS Bedrock / GCP Vertex AI 与 MCP 注册治理。 | 实现含敏感字段外呼阻断/自动脱敏与命中缓存 `TTFT < 5ms` 零上游消耗 |

---

## 文档维护与迭代约定

1. **单一架构事实源**：后续凡涉及数据库新增表结构、控制面核心实体变化或网关主链路策略升级，均同步更新本文件对应章节及末尾修订日志。
2. **契约细节分层引用**：具体 Redis Lua 脚本参数顺序与内存淘汰公式，详见底层技术契约 [tech-spec.md](file:///d:/antigravity-data/learn/FluxGate/docs/tech-spec.md)；各阶段专项方案保留于 `docs/stage*-*.md`。

| 版本 | 日期 | 修订人 / 基线 | 核心变更说明 |
| :--- | :--- | :--- | :--- |
| **v1.0** | 2026-11-30 | `Stage 8B` (`725b374`) | 对标行业企业模型网关建设方案与 LiteLLM，建立 FluxGate 全局产品与技术主设计文档，固化已落地架构、实库/Redis 契约、压测结论及 Stage 9~11 差距补齐路线图 |
| **v1.1** | 2026-11-30 | `Stage 9A` | 落地外部凭证池（`provider_credentials` + `/credentials`）、模型注册一站式绑外部 Key（`/api/admin/models/register`）、`extra_headers` 注入与虚拟 Key 白名单/过期/验权控制闭环；同步更新文档状态 |
