# FluxGate 技术架构与工程契约说明书 (Tech Spec v2.0)

> **项目定位**：面向企业级内部 AI 流量底座的高并发多租户大模型 API 网关与全栈可观测平台（系统管理员即企业 Token/预算治理负责人，聚焦 ToB Infra，剔除 ToC 个人卡密充值商城）  
> **核心技术栈**：Go 1.23+ · `net/http` · MySQL 8.0 · Redis 8 (Lua + Pub/Sub) · Kafka 3.8 (KRaft) · Next.js 15 (TypeScript + Tailwind + Recharts)  
> **演进背景**：针对开源网关 `One-API` 在高并发流式场景下的 **TOCTOU 竞态超刷、网关崩溃吞钱死账、野生协程写日志打爆连接池、静态权重路由缺乏慢节点感知** 等核心痛点，进行架构级重塑（抽骨留肉、独立自研），并吸收 `One-API` 刚需多协议与 `LiteLLM` 企业治理设计完成多轮迭代。

---

## 1. 系统边界与“抽骨留肉”范围界定

### 1.1 核心目标（In-Scope）
1. **统一协议接入与异构转换（Adaptor 层）**
   - 对外暴露标准 OpenAI 兼容接口（`POST /v1/chat/completions`，支持非流式 JSON 与 SSE 流式响应）。
   - 内置 3 类上游协议适配器：`OpenAI 标准兼容适配器`（覆盖 OpenAI / DeepSeek / vLLM / Qwen）、`Anthropic Claude Messages 异构流式适配器`、`可编程故障注入 Mock 适配器`。
2. **高并发数据面四大核心机制（Data Plane）**
   - **多级缓存鉴权与路由热更新**：`L1 本地缓存 + L2 Redis + singleflight 防击穿 + Redis Pub/Sub 秒级广播失效`。
   - **三维分布式限流（Redis + Lua）**：单次 RTT 原子校验 `In-flight 并发活跃流数` + `RPM 加权滑动窗口` + `TPM 延迟回填式令牌桶`。
   - **两阶段原子配额计费与自愈对账（Reserve–Settle/Release + Reconciler）**：`available / frozen` 双账本隔离，解决流式未知消耗预扣与网关 `kill -9` 崩溃导致的孤儿冻结死账。
   - **TTFT/TPOT-EWMA 动态评分 + P2C 负载均衡 + 三级语义熔断**：感知大模型首字延迟与吐字速率，首字节写出前静默故障转移（Failover），按 `401/402`、`429 Retry-After`、`5xx/慢响应` 分级熔断与半开自愈。
3. **高可靠异步账单总线（Billing & Audit Pipeline）**
   - 基于 **Kafka（按 `tenant_id` 分区）+ 本地磁盘 WAL 降级兜底**，消费端固定 Worker 池聚合 `Batch Insert` 幂等落库并合并同租户额度更新，彻底消除 MySQL 行锁争用与连接池耗尽。
4. **现代化全栈控制台（Web Console）**
   - 聚焦 4 个高交互视图：全局监控大盘、渠道健康与三级熔断实时矩阵、租户/API Key 配额账本、实时 SSE 流式调试台（Playground）。

### 1.2 明确剔除项（Out-of-Scope）
- 剔除个人站长灰产/电商逻辑：不做卡密兑换码（`redemptions`）、个人收款码支付、邀请返佣（`aff_code`）、邮件验证码轰炸、社交登录与公告论坛。
- 剔除 40+ 冷门长尾模型胶水代码，聚焦高并发网关内核与适配器扩展契约。

---

## 2. 总体架构与请求全生命周期

```mermaid
flowchart TB
    Client["客户端 / SDK<br/>(OpenAI 协议)"] --> Auth["1. 多级缓存鉴权<br/>(L1 Local + L2 Redis + Singleflight)"]
    Auth --> RL["2. 三维分布式限流 (Lua)<br/>(In-flight ZSET + RPM + TPM)"]
    RL --> QuotaRes["3. 两阶段配额预留 (Lua)<br/>(Reserve 冻结 + ZSET 超时登记)"]
    QuotaRes --> Router["4. 路由与负载均衡<br/>(Ability 索引 -> 三级熔断过滤 -> P2C + EWMA)"]
    Router --> Adaptor["5. 协议转换与 SSE 流式代理<br/>(Context 级联取消 + TTFT/TPOT 打点)"]
    
    Adaptor -->|"首包前上游失败"| Retry{"可重试且未写首包?"}
    Retry -->|"Yes: 更新熔断器"| Router
    Retry -->|"No: 全额释放"| QuotaRel["Lua Release 秒退预冻额度"]
    
    Adaptor -->|"流正常结束 / 客户端中断"| QuotaSet["6. Lua Settle 实扣多退少补<br/>+ 归还 In-flight 槽与回填 TPM"]
    QuotaSet --> KafkaProd["7. 异步投递 UsageEvent<br/>(Kafka 主通道 + 本地 WAL 兜底)"]
    KafkaProd --> Consumer["8. Kafka 批量幂等消费池<br/>(Batch Insert 账本/日志 + 聚合更新租户额度)"]
    
    Reconciler["后台守护: Quota Reconciler<br/>(定时扫描 ZSET 超时孤儿预占单)"] -.->|"崩溃自愈回滚/补结"| QuotaSet
```

---

## 3. 仓库目录结构规范（Monorepo 标准布局）

工程根目录：`FluxGate/`

```text
FluxGate/
├── cmd/
│   ├── fluxgate/            # 网关主程序入口 (支持 --role=all|gateway|worker 拆分或一体运行)
│   └── mock-upstream/       # 可编程 SSE 流式与故障注入靶场服务 (用于压测与混沌验证)
├── internal/
│   ├── config/              # 配置结构体与环境变量加载
│   ├── domain/              # 核心领域实体、错误码定义与跨层接口契约
│   ├── cache/               # L1 本地缓存 + L2 Redis + singleflight + Pub/Sub 失效广播
│   ├── ratelimit/           # 三维分布式限流器封装 (In-flight / RPM / TPM)
│   ├── quota/               # Token 预估器、Lua 两阶段计费引擎、Reconciler 孤儿账单对账协程
│   ├── balancer/            # Ability 内存路由表、Peak-EWMA 指标器、P2C 选路器、三级语义熔断器
│   ├── adaptor/             # Adaptor 六步标准接口及实现 (openai / anthropic / mock)
│   ├── proxy/               # 核心 Relay 编排器、SSE 流式拦截解析器、HTTP Transport 连接池
│   ├── billing/             # Kafka 异步 Producer、本地磁盘 JSONL WAL 降级器、Batch 幂等消费者
│   ├── control/             # 管理面 RESTful API (JWT 登录、租户/Key/渠道管理、监控聚合查询)
│   └── pkg/                 # 基础工具库 (slog 日志、UUIDv7 生成器、SHA-256/AES 加密、Prometheus 指标)
├── scripts/
│   └── lua/                 # 通过 //go:embed 嵌入的原子 Lua 脚本集
│       ├── ratelimit_acquire.lua
│       ├── ratelimit_complete.lua
│       ├── quota_reserve.lua
│       ├── quota_settle.lua
│       └── quota_release.lua
├── migrations/              # MySQL 8.0 初始化与版本迁移 SQL
├── benchmarks/              # k6 压测脚本 (含同步 DB 对照组 vs FluxGate 全链路组)
├── web/                     # Next.js 15 + TypeScript + Tailwind + Shadcn/UI 全栈控制台
├── deployments/             # docker-compose.yml 及 Dockerfile
└── docs/
    └── tech-spec.md         # 本技术架构说明书
```

---

## 4. 存储层设计契约（MySQL 8.0 Schema）

### 4.1 金额与唯一标识规范
- **微元整数计费单位（Micro-Quota）**：定义 `1 USD = 500,000 micro_quota`，全链路使用有符号 `BIGINT`（Go `int64`），严禁使用 `FLOAT/DOUBLE`。
- **有序全局请求 ID**：`request_id` 统一采用 **UUIDv7**（前 48 bit 为毫秒级时间戳），保证高并发插入 `UNIQUE KEY (request_id)` 时具备单调递增局部性，避免 InnoDB B+Tree 随机页分裂。
- **凭证安全存储**：客户端 `API Key`（形如 `sk-fg-xxxx`）仅在创建时明文返回一次，数据库仅存储 `SHA-256` 哈希值与掩码前缀；上游渠道 API Key 采用 `AES-256-GCM` 加密存储。

### 4.2 核心表 DDL（共 6 张高内聚表）

```sql
-- 1. 企业租户表 (替代原版杂乱的个人站长 users 表)
CREATE TABLE tenants (
    id            BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    name          VARCHAR(64)     NOT NULL COMMENT '租户/工作空间名称',
    tier_group    VARCHAR(32)     NOT NULL DEFAULT 'default' COMMENT '路由分组(default/vip/enterprise)',
    status        TINYINT         NOT NULL DEFAULT 1 COMMENT '1:启用 2:冻结',
    total_quota   BIGINT          NOT NULL DEFAULT 0 COMMENT '累计授信总额度(micro_quota)',
    used_quota    BIGINT          NOT NULL DEFAULT 0 COMMENT '已结算消耗额度(由账单消费者幂等累加)',
    rpm_limit     INT             NOT NULL DEFAULT 600 COMMENT '租户级每分钟请求上限',
    tpm_limit     INT             NOT NULL DEFAULT 500000 COMMENT '租户级每分钟Token上限',
    max_inflight  INT             NOT NULL DEFAULT 50 COMMENT '租户级最大并发活跃流数',
    created_at    DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at    DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    KEY idx_tier_status (tier_group, status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- 2. 客户端 API Key 表
CREATE TABLE api_keys (
    id              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    tenant_id       BIGINT UNSIGNED NOT NULL,
    name            VARCHAR(64)     NOT NULL,
    key_prefix      VARCHAR(16)     NOT NULL COMMENT '展示前缀 如 sk-fg-8a2f',
    key_hash        CHAR(64)        NOT NULL COMMENT 'SHA-256(raw_key)',
    status          TINYINT         NOT NULL DEFAULT 1 COMMENT '1:启用 2:禁用',
    quota_limit     BIGINT          NOT NULL DEFAULT -1 COMMENT '-1:不限(共享租户池) >=0:子配额上限',
    used_quota      BIGINT          NOT NULL DEFAULT 0 COMMENT '该Key累计已结算消耗',
    allowed_models  JSON            NULL COMMENT '允许访问的模型白名单, NULL表示不限',
    rpm_limit       INT             NOT NULL DEFAULT 120,
    tpm_limit       INT             NOT NULL DEFAULT 100000,
    max_inflight    INT             NOT NULL DEFAULT 20,
    expires_at      DATETIME(3)     NULL,
    created_at      DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at      DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    UNIQUE KEY uk_key_hash (key_hash),
    KEY idx_tenant_id (tenant_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- 3. 上游供应商渠道表
CREATE TABLE channels (
    id              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    name            VARCHAR(64)     NOT NULL,
    provider_type   VARCHAR(32)     NOT NULL COMMENT 'openai | anthropic | mock',
    base_url        VARCHAR(255)    NOT NULL,
    api_key_cipher  TEXT            NOT NULL COMMENT 'AES-256-GCM加密后的上游密钥',
    models          JSON            NOT NULL COMMENT '支持的模型数组',
    model_mapping   JSON            NULL COMMENT '请求模型名 -> 上游真实模型名映射',
    tier_groups     JSON            NOT NULL COMMENT '开放给哪些租户分组',
    priority        INT             NOT NULL DEFAULT 0 COMMENT '静态优先级分层(越大越优先)',
    weight          INT             NOT NULL DEFAULT 100 COMMENT '同优先级基础权重',
    status          TINYINT         NOT NULL DEFAULT 1 COMMENT '1:启用 2:手动禁用 3:L1硬熔断摘除',
    trip_reason     VARCHAR(255)    NOT NULL DEFAULT '' COMMENT '硬熔断原因记录(如401/402)',
    created_at      DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at      DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- 4. 渠道能力倒排路由表 (随渠道变更在事务内同步维护，供内存索引秒级加载)
CREATE TABLE channel_abilities (
    id          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    tier_group  VARCHAR(32)     NOT NULL,
    model       VARCHAR(64)     NOT NULL,
    channel_id  BIGINT UNSIGNED NOT NULL,
    enabled     TINYINT(1)      NOT NULL DEFAULT 1,
    priority    INT             NOT NULL DEFAULT 0,
    weight      INT             NOT NULL DEFAULT 100,
    UNIQUE KEY uk_group_model_channel (tier_group, model, channel_id),
    KEY idx_route_lookup (tier_group, model, enabled, priority DESC)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- 5. 不可变配额资金流水表 (对账与重算余额的唯一事实源 Source of Truth)
CREATE TABLE quota_ledger (
    id                 BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    request_id         VARCHAR(36)     NOT NULL COMMENT 'UUIDv7 或管理操作单号',
    tenant_id          BIGINT UNSIGNED NOT NULL,
    api_key_id         BIGINT UNSIGNED NOT NULL DEFAULT 0,
    event_type         TINYINT         NOT NULL COMMENT '1:消费结算 2:管理员授信充值 3:对账冲正',
    delta_quota        BIGINT          NOT NULL COMMENT '额度变动值(消费为负, 充值为正)',
    prompt_tokens      INT             NOT NULL DEFAULT 0,
    completion_tokens  INT             NOT NULL DEFAULT 0,
    created_at         DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    UNIQUE KEY uk_req_event (request_id, event_type),
    KEY idx_tenant_time (tenant_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- 6. 请求可观测审计日志表
CREATE TABLE usage_logs (
    id                 BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    request_id         VARCHAR(36)     NOT NULL COMMENT 'UUIDv7',
    tenant_id          BIGINT UNSIGNED NOT NULL,
    api_key_id         BIGINT UNSIGNED NOT NULL,
    channel_id         BIGINT UNSIGNED NOT NULL,
    provider_type      VARCHAR(32)     NOT NULL,
    requested_model    VARCHAR(64)     NOT NULL,
    actual_model       VARCHAR(64)     NOT NULL,
    is_stream          TINYINT(1)      NOT NULL DEFAULT 0,
    status_code        SMALLINT        NOT NULL,
    prompt_tokens      INT             NOT NULL DEFAULT 0,
    completion_tokens  INT             NOT NULL DEFAULT 0,
    reserved_quota     BIGINT          NOT NULL DEFAULT 0,
    cost_quota         BIGINT          NOT NULL DEFAULT 0,
    ttft_ms            INT             NOT NULL DEFAULT 0 COMMENT '首Token耗时(ms)',
    total_latency_ms   INT             NOT NULL DEFAULT 0 COMMENT '端到端总耗时(ms)',
    retry_count        TINYINT         NOT NULL DEFAULT 0,
    finish_status      VARCHAR(32)     NOT NULL COMMENT 'ok|client_canceled|upstream_error|reconciled',
    error_code         VARCHAR(64)     NOT NULL DEFAULT '',
    created_at         DATETIME(3)     NOT NULL,
    UNIQUE KEY uk_request_id (request_id),
    KEY idx_tenant_created (tenant_id, created_at),
    KEY idx_channel_created (channel_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
```

---

## 5. Redis 核心数据结构与 Lua 原子契约

### 5.1 Redis Cluster 兼容性设计（Hash Tag 规范）
所有涉及同一租户的计费与限流 Key，统一携带 **`{t:<tenant_id>}`** Hash Tag。即使线上部署为 **Redis Cluster 分片集群**，同一租户的主账户、子 Key 额度、在途预占 ZSET 也必定路由至同一个 CRC16 Slot，彻底规避多 Key Lua 脚本的 `CROSSSLOT` 报错。

### 5.2 两阶段原子配额状态机（Reserve / Settle / Release + Reconciler）

#### Key 布局
- `fg:q:{t:<tid>}:acct` (Hash)：`avail`（当前可用微元额度）, `frozen`（在途冻结总额度）
- `fg:q:{t:<tid>}:key:<kid>` (Hash)：`avail`（子 Key 剩余可用额度）, `frozen`, `unlimited` (`0` 或 `1`)
- `fg:q:{t:<tid>}:resv:<req_id>` (Hash)：`kid`, `reserved`（预冻金额）, `state` (`RESERVED` | `SETTLED` | `RELEASED`), `ts_ms`
- `fg:q:{t:<tid>}:inflight` (ZSET)：`member = <req_id>`, `score = expire_unix_ms`（默认 `now + 300,000ms` 即 5 分钟租约）
- `fg:q:active_tenants` (Set)：记录当前存在活跃在途单的 `tid` 集合，供 Reconciler 高效定点扫描（避免全库 `SCAN`）。

#### 预冻结估算公式
$$\text{ReserveQuota} = \lceil (\text{EstPromptTokens} + \text{MaxCompletionTokens} \times \text{CompletionRatio}) \times \text{ModelRatio} \times \text{GroupRatio} \rceil$$
- 若请求未传 `max_tokens`，按模型配置的默认安全预估窗口（如 `4096`）计算预冻上限，流结束后毫秒级退还差额。

#### 状态流转与并发竞态防御矩阵（零死账、零双扣）

| 脚本动作 | 触发时机 | 原子执行逻辑与幂等/竞态兜底 |
| :--- | :--- | :--- |
| **`quota_reserve.lua`** | 转发上游前 | 1. 若账本 Key 未加载，返回 `CACHE_MISS` 由 Go 层通过 `singleflight` 从 MySQL 加载初始化；<br>2. 同时校验 `acct.avail >= R` 且（若 `unlimited == 0`）`key.avail >= R`，任一不足立即返回 `INSUFFICIENT_QUOTA`（0 超刷）；<br>3. 原子执行 `avail -= R`、`frozen += R`；<br>4. 写入 `resv:<req_id>` (`state=RESERVED`) 并加入 `inflight` ZSET。 |
| **`quota_settle.lua`** | 流正常结束 / 客户端中途断流 | 读取 `resv:<req_id>.state`：<br>• **`SETTLED`**：幂等直接返回 `ALREADY_SETTLED`；<br>• **`RESERVED`（常规路径）**：`frozen -= R`，`avail += (R - actual_cost)`（退多补少），标记 `state=SETTLED`（保留 1 小时墓碑防重），`ZREM inflight <req_id>`；<br>• **`RELEASED`（极端慢流晚于 Reconciler 超时回滚）**：直接从 `avail -= actual_cost` 补扣实耗，标记 `state=SETTLED`，确保真实消耗绝不漏记。 |
| **`quota_release.lua`** | 首包前上游报错 / Reconciler 超时回收 | 读取 `resv:<req_id>.state`：<br>• 非 `RESERVED`：幂等忽略并确保 `ZREM inflight <req_id>`；<br>• **`RESERVED`**：`frozen -= R`、`avail += R` 全额退回，标记 `state=RELEASED`（保留 1 小时墓碑），`ZREM inflight <req_id>`。 |

#### 孤儿账单守护协程（Quota Reconciler）
- 每 `15s` 轮询 `fg:q:active_tenants` 下各租户的 `inflight` ZSET 中 `score < now_ms` 的超时 `req_id`：
  1. 先查 `usage_logs` 是否已有该 `req_id` 落库记录（应对网关写完 Kafka 后未跑完 Redis Settle 即崩溃的极窄窗口）：若有记录则按实耗调 `quota_settle.lua`，若无记录则调 `quota_release.lua` 全额释放冻结款并写一条 `reconciled` 审计记录。
- 每 `10m` 执行一次冷热账本抽样对账：校验 `MySQL(total_quota - used_quota - Kafka未消费水位)` 与 `Redis(avail + frozen)` 偏差，输出 Prometheus 对账指标。

---

### 5.3 三维分布式限流器（`ratelimit_acquire.lua` & `ratelimit_complete.lua`）

在同一个 `{t:<tid>}` Slot 内同时支持 **租户级 + API Key 级** 三维控制：
1. **并发流数限制（Max In-flight Streams）**
   - 使用 ZSET `fg:rl:{t:<tid>}:k:<kid>:inf`（`score = expire_ms, member = req_id`）。每次 `acquire` 前先执行 `ZREMRANGEBYSCORE -inf now_ms` 自动清理崩溃节点的僵尸槽位，再判断 `ZCARD < max_inflight`。
2. **RPM 限制（O(1) 双窗口加权滑动窗口）**
   - 摒弃高内存消耗的逐请求时间戳 ZSET，采用 **双固定分钟桶加权计数（Sliding Window Counter）**：
     $$\text{EstCount} = \text{PrevMinCount} \times \left(1 - \frac{\text{ElapsedMsInCurrMin}}{60000}\right) + \text{CurrMinCount}$$
   - $O(1)$ 空间复杂度，且彻底消除固定窗口在分钟交界处的 $2\times$ 流量突刺。
3. **TPM 限制（延迟回填式令牌桶 Delayed-Refill Token Bucket）**
   - `acquire(est_prompt_tokens)`：按时间差补充令牌，只要当前桶余量 `tokens >= est_prompt_tokens` 即扣减 Prompt 部分并放行；
   - `complete(req_id, actual_completion_tokens)`：流结束时从桶中补扣 `actual_completion_tokens`（允许单次长回答让桶余额短时跌至负数，自然等待速率恢复后再放行后续请求），同时 `ZREM` 归还并发流槽位。

---

## 6. 动态路由、负载均衡与三级语义熔断

### 6.1 流式感知 Peak-EWMA + P2C 选路算法
针对大模型响应时长与输出字数强耦合的特性，**严禁使用请求总耗时计算负载**，改为在 `proxy` 流式拦截器中精确采集两项核心指标：
- **`TTFT`（Time To First Token，首有效内容块耗时 ms）**
- **`TPOT`（Time Per Output Token，流生成阶段平均单 Token 耗时 ms）**

采用非对称衰减因子（慢化快敏感 $\alpha_{\text{up}} = 0.5$，恢复平缓 $\alpha_{\text{down}} = 0.2$）无锁更新渠道指标，定义单渠道实时负载代价（越小越优）：
$$\text{Cost}(c) = \frac{\left(\text{EWMA\_TTFT}_c + 20 \times \text{EWMA\_TPOT}_c\right) \times \left(1 + \text{Inflight}_c\right)}{\text{Weight}_c}$$

**选路流程**：
1. 从内存 `Ability` 路由表中取出 `(tier_group, model)` 最高可用 `priority` 层的候选渠道（过滤掉熔断不可用渠道；若最高层全军覆没，自动降级至下一 `priority` 层）；
2. 若健康候选数 $> 2$，执行 **P2C（Power of Two Choices）** 随机抽取 2 个渠道，选择 $\text{Cost}(c)$ 更低者；若 $\le 2$，直接选最低者。

### 6.2 三级错误语义熔断状态机（Semantic Circuit Breaker）

| 熔断级别 | 触发条件（上游 HTTP 状态码 / 响应特征） | 处置策略与恢复机制 |
| :--- | :--- | :--- |
| **L1 瞬时硬熔断**<br>(`HardTripped`) | `401 Unauthorized`、`402 Payment Required`、明确余额耗尽或封号错误码 | **单次即刻熔断**：内存立即摘除，异步更新 MySQL `channels.status = 3` 并通过 Redis Pub/Sub 广播全集群摘流告警，需管理员换 Key 后手动恢复。 |
| **L2 冷却退避隔离**<br>(`CoolingDown`) | `429 Too Many Requests` | **精准冷却挂起**：优先解析上游响应头 `Retry-After`（夹逼在 `[2s, 120s]`，无此头则按 `5s * 2^n` 指数退避），期间暂停分配新流量，**不污染 5xx 错误率窗口**，到期自动恢复。 |
| **L3 滑窗半开熔断**<br>(`Open` $\leftrightarrow$ `HalfOpen`) | `500/502/503/504`、连接超时、或单次 `TTFT > 8000ms` 慢响应 | **60s 滚动时间窗（10 桶 × 6s）**：窗口样本数 $\ge 10$ 且异常/慢响应率 $\ge 40\%$ 时进入 `Open` 隔离 `30s`；到期转入 `HalfOpen` 放行 `3` 个探测请求，全成功则回 `Closed`，任一失败重新 `Open`。 |

### 6.3 流式重试安全边界（Failover Safety Rule）
- 维护请求级布尔标志 `firstChunkFlushed`：
  - **当 `firstChunkFlushed == false` 时**：若上游建连超时、返回 `429/5xx` 或首包前断开，网关自动拉黑当前请求已试渠道，在候选池内透明重试（最多 `2` 次 Failover），客户端完全无感知；
  - **当 `firstChunkFlushed == true` 时**：由于客户端已收到部分 SSE Token，**严禁静默切换上游重吐**！立即向客户端发送标准 SSE 错误帧，中断流并按网关侧已实时统计的转发 chunk Token 数执行 `Settle` 结算。

---

## 7. Kafka 异步账单流水线与降级容灾

1. **分区有序与去行锁设计**
   - Topic：`fluxgate.usage.events`，**Partition Key 固定为 `tenant_id`**。
   - **架构收益**：同一租户的所有扣费事件必然路由到同一个 Partition，由单一 Consumer Worker 串行处理；Worker 每攒够 `200` 条或每 `200ms` 触发一次批量刷盘：
     - `INSERT IGNORE INTO quota_ledger (...) VALUES (...), (...)`（基于 `uk_req_event` 严格幂等）；
     - `INSERT IGNORE INTO usage_logs (...) VALUES (...), (...)`（基于 `uk_request_id` 严格幂等）；
     - 在内存中将本批次真正新插入成功的流水按 `tenant_id` / `api_key_id` 聚合成**单条累加更新**（如 200 次调用合并为 1 次 `UPDATE tenants SET used_quota = used_quota + ?`），**彻底消灭多协程并发更新同一行导致的 InnoDB 行锁等待与连接池耗尽**。
2. **本地 WAL 磁盘降级兜底**
   - 若 Kafka 集群短暂不可用或异步发送队列满，Producer 自动降级追加写入本地 `data/wal/usage_<ts>.jsonl`，后台补偿协程在 Kafka 恢复后自动重放并清理归档，实现**账单事件零丢失**。

---

## 8. 控制面 API 与全栈控制台契约（Next.js 15）

### 8.1 核心 REST API 清单
- **数据面转发**：
  - `POST /v1/chat/completions`（兼容 OpenAI SDK 流式/非流式，响应头额外注入 `X-FluxGate-Request-Id`、`X-FluxGate-Channel-Id`、`X-FluxGate-TTFT-Ms`、`X-FluxGate-Reserved-Quota`）
  - `POST /v1/messages`（Stage 7C：原生 Anthropic Messages 协议，兼容 `x-api-key` 与 `Authorization: Bearer` 鉴权，支持 Anthropic ↔ OpenAI 双向实时转译与跨协议故障转移）
  - `POST /v1/embeddings` 与 `POST /v1/rerank`（Stage 6A：向量化与 RAG 文档重排序）
  - `POST /v1/images/generations`、`POST /v1/audio/speech`、`POST /v1/audio/transcriptions`（Stage 7C：文生图按张/分辨率计费、TTS 二进制音频流透传与按千字符计费、STT Multipart 上传与按秒计费）
  - `GET /v1/models`（返回当前 API Key 所属分组可用模型列表）
- **观测与监控**：
  - `GET /metrics`（Stage 7B：标准 Prometheus Exposition 文本指标）
- **控制面管理（`/api/admin/*`，JWT 鉴权）**：
  - `POST /api/admin/auth/login`
  - `GET | POST | PATCH /api/admin/tenants`（含周期预算字段与额度授信充值 `POST /api/admin/tenants/{id}/grant`）
  - `GET | POST | PATCH | DELETE /api/admin/api-keys`（含独立周期预算字段）
  - `GET | POST | PATCH | DELETE /api/admin/channels`（含手动恢复熔断 `POST /api/admin/channels/{id}/reset-breaker`）
  - `GET /api/admin/channels/runtime-stats`（实时返回各渠道 EWMA TTFT/TPOT、活跃流数、三级熔断与集群同步状态）
  - `GET | POST | DELETE /api/admin/pricings`（动态模型计费管理，支持 `chat`/`embedding`/`rerank`/`image`/`audio_tts`/`audio_stt`）
  - `GET /api/admin/metrics/overview`（时间序列聚合：QPS、Token 消耗、P50/P95/P99 TTFT、渠道分布）
  - `GET /api/admin/logs` 与 `GET /api/admin/logs/{request_id}`（全链路排障回放、上游 `attempts_json` 轨迹、脱敏请求/响应摘要与 `rejected` 拦截记录）
  - `GET | POST /api/admin/alerts/rules`、`DELETE /api/admin/alerts/rules/{id}`、`POST /api/admin/alerts/rules/{id}/test`、`POST /api/admin/alerts/evaluate`、`GET /api/admin/alerts/events`（内置主动告警引擎与飞书/钉钉/企微 Webhook）

### 8.2 前端六大核心视图（`web/`）
1. **`/dashboard` 全局可观测大盘**：核心 KPI 卡片 + Recharts 双轴趋势图（请求吞吐 / Token 消耗速率 / P50 & P95 & P99 TTFT 对比折线）。
2. **`/channels` 渠道负载与熔断态势矩阵**：可视化展示各渠道 `Priority/Weight`、实时 `EWMA TTFT`、`In-flight` 并发进度条、三级熔断与 Redis 集群同步状态徽章，支持热更新全类型模型计费目录。
3. **`/tenants` 租户与 API Key 账本中心**：签发带掩码的 `sk-fg-xxxx` 密钥，配置 RPM/TPM/并发与日/月自动重置周期预算（进度条 + 下次重置倒计时），实时展示 **「Redis 可用 / 冻结 / 周期消耗」**。
4. **`/logs` 全链路排障审计中心**：按状态分类（异常 / 慢响应 / 重试）、租户、渠道、模型与 `request_id` 检索，右滑抽屉透视脱敏请求响应与 `attempts_json` 多渠道 Failover 时间轴。
5. **`/alerts` 主动告警规则与推送记录**：配置熔断/错误率/预算告警规则，管理冷却窗口，测试并追踪飞书/钉钉/企微/通用 Webhook 发送回执。
6. **`/playground` 多协议与多模态调试台**：支持 OpenAI Chat、Claude 原生 `/v1/messages`（`x-api-key`）、文生图 `/v1/images/generations`、TTS/STT 语音闭环、Embeddings 与 Rerank，右侧 Telemetry 实时显示延迟与两阶段配额流水。

---

## 9. 阶段 5 验收标准与基准压测方案（简历硬指标来源）

通过内置 `cmd/mock-upstream` 与 `benchmarks/` 下的 `k6` 脚本，在同一环境执行三组标准验收实验：

1. **实验 A：单租户高并发扣费与防超刷压测**
   - 条件：给测试租户仅充值刚好够 `100` 次调用的定额配额，使用 `200` 并发虚拟用户瞬间发起 `2000` 次流式请求。
   - 验收红线：**最终成功放行严格 $\le 100$ 次，Redis 与 MySQL 最终可用余额严格 $\ge 0$（0 负值超刷）**；对比同步 SQL 扣费基线，统计峰值 QPS 提升倍数、网关自身代理转发开销 P99（目标 `< 5ms`）及 MySQL 活跃连接数下降比例。
2. **实验 B：上游慢节点与 429 混沌注入实验**
   - 条件：配置 3 个同优先级 Mock 渠道（渠道 1 正常 `TTFT=120ms`，渠道 2 注入慢响应 `TTFT=6000ms`，渠道 3 注入 30% 概率 `429 Retry-After: 5`）。
   - 验收红线：验证 P2C + EWMA 在数秒内自动压低慢节点权重，L2/L3 熔断器自动隔离异常并半开恢复，对比静态随机路由统计整体请求成功率（目标 `> 99.5%`）与全局 P95 TTFT 降幅。
3. **实验 C：`kill -9` 进程强杀账本自愈实验**
   - 条件：在 `100` 条长流式请求传输中途，直接 `kill -9` 强杀网关主进程，随后重启服务等待 Reconciler 扫描周期。
   - 验收红线：所有未完成孤儿预占单 100% 自动回滚或按实结清，**`frozen` 归零无泄漏，Redis 与 MySQL `quota_ledger` 账本误差 = 0**。

---

## 10. 阶段 6A 演进：One-API 刚需全协议、动态计费热更新与 SQL 聚合优化

基于对 `One-API`（本地参考库 `one-api-ref`）的源码级协议对齐与基准对比，阶段 6A 落地了以下关键升级：

1. **完整 Chat 协议与双向工具链翻译（[entities.go](file:///d:/antigravity-data/learn/FluxGate/internal/domain/entities.go)、[openai.go](file:///d:/antigravity-data/learn/FluxGate/internal/adaptor/openai.go)、[anthropic.go](file:///d:/antigravity-data/learn/FluxGate/internal/adaptor/anthropic.go)）**
   - **`ChatMessage` 多态内容编解码**：自定义 `MarshalJSON` / `UnmarshalJSON`，同时无损兼容纯文本 `string`、`null`（assistant 发起工具调用）与多模态 `[]ContentPart`（`text` + `image_url` HTTP URL / `data:image/...;base64,...`）。
   - **`tools / tool_choice / tool_calls` 全双向转换**：支持 OpenAI `tools` ↔ Anthropic `tools (input_schema)`，模型回复 `tool_calls` ↔ Anthropic `tool_use` 分片与流式拼接，以及连续 `role: "tool"` 消息自动合并为合法的 Anthropic `user` 回合 `tool_result` 块。
   - **深度思考流与缓存折算字段**：原生透传 `reasoning_content`（兼容 DeepSeek-R1）及 Anthropic `thinking_delta` 互转；识别 `usage.prompt_tokens_details.cached_tokens` 命中提示词缓存的优惠输入扣费。
2. **企业 RAG 刚需双接口（[embeddings_rerank.go](file:///d:/antigravity-data/learn/FluxGate/internal/proxy/embeddings_rerank.go)）**
   - 新增 **`POST /v1/embeddings`**（支持单条与批量文本数组输入）与 **`POST /v1/rerank`**（兼容 Cohere / BGE 重排序格式）。
   - 共享统一高并发数据面管线：`API Key 鉴权 → Redis Lua 三维限流 → 两阶段 Reserve 冻结 → P2C+EWMA 选路/跨渠道故障转移 → Settle 实扣 → Kafka/WAL 异步审计`。
3. **动态模型计费目录与热更新（[002_stage6a_model_pricings.sql](file:///d:/antigravity-data/learn/FluxGate/migrations/002_stage6a_model_pricings.sql)、[pricing.go](file:///d:/antigravity-data/learn/FluxGate/internal/proxy/pricing.go)）**
   - 新增 `model_pricings` 数据表（`input_micro_per_1k`、`output_micro_per_1k`、`cached_input_micro_1k`、`per_call_micro`），通过 `GET | POST | DELETE /api/admin/pricings` 与 L1 内存原子快照 + Redis Pub/Sub（`kind="pricings"`）实现全集群毫秒级热改价。
   - 升级预扣分Token估算器 `EstimatePromptTokens`：结合 CJK 中文字符密度（`0.75 tok/rune`）、ASCII 比例、ChatML 角色分隔符、Vision 图片 `low/high` Tile 与 Tool Schema JSON 长度进行准确预估。
4. **可观测查询 SQL 聚合重构（[store.go](file:///d:/antigravity-data/learn/FluxGate/internal/repo/mysql/store.go)）**
   - 为 `usage_logs` 增加 `(created_at)` 索引 `idx_created_at`，将 `AggregateOverview` 重构为 3 条 MySQL 服务端聚合查询（总览 `COUNT/SUM/AVG`、时间桶 `GROUP BY FLOOR(UNIX_TIMESTAMP/bucketSec)`、渠道占比 `GROUP BY channel_id, provider_type`）加最近 `LIMIT 5000` 样本计算 P50/P95/P99 TTFT，消除全表扫描导致的 OOM 风险。
5. **生产本地化配置与全中文控制台（[local-mysql-redis.yaml](file:///d:/antigravity-data/learn/FluxGate/configs/local-mysql-redis.yaml)、`web/`）**
   - 完成全站控制台 `zh-CN` 中文化，`/channels` 新增 **「模型计费目录」** 管理面板，`/playground` 升级为支持 Chat / `deepseek-reasoner` 深度思考 / Function Calling / Embeddings / Rerank 的多协议调试台。

---

## 11. 阶段 7 演进蓝图（ToB 企业级高可用、可观测与多模态对齐）

围绕“企业内部统一 AI 基础设施网关”定位，阶段 7 拆分为三个递进子阶段执行（设计详情见 [stage7-dev-guide.md](file:///d:/antigravity-data/learn/FluxGate/docs/stage7-dev-guide.md)，待办边界见 [roadmap-todo.md](file:///d:/antigravity-data/learn/FluxGate/docs/roadmap-todo.md)）：

| 子阶段 | 主题 | 核心交付 |
| :--- | :--- | :--- |
| **Stage 7A** | **集群级熔断协同 & 周期预算自动重置** | 1. 基于 Redis + Pub/Sub 的 `Open / Cooling 429 / HardTripped / Reset` 跨实例实时状态同步与冷启动水合；<br>2. 租户与 API Key 维度的 `daily` / `monthly` 周期预算及基于 Lua 惰性窗口翻篇（Lazy Rollover）的零点/月初自动清零。 |
| **Stage 7B** | **全链路排障追踪 + Prometheus 指标 + 主动告警** | 1. 请求失败/慢调用排障轨迹快照与控制台 **`/logs`** 排障回放抽屉；<br>2. 原生 **`GET /metrics`** Prometheus 暴露；<br>3. 告警规则引擎 + 冷却防风暴 + 飞书/钉钉/企业微信/Webhook 通知中心 **`/alerts`**。 |
| **Stage 7C** | **多方言原生入口 + 生图与语音多模态端点** | 1. **`POST /v1/messages`** Anthropic 原生入口（`x-api-key` 支持、Claude Code CLI 直连、双向 SSE 状态机反向互转）；<br>2. **`POST /v1/images/generations`**（文生图按张/分辨率定价）、**`POST /v1/audio/speech`**（TTS 按字符计费与二进制音频流透传）、**`POST /v1/audio/transcriptions`**（STT 有界 Multipart 音频解析）。 |

---

## 12. 阶段 8 演进：多云渠道管理（微软云 / 移动云 / 私有云）与模型治理中心

为支持企业多云混合架构下的模型路由统一管控，阶段 8 落地以下升级（详见 [stage8-multicloud-models.md](file:///d:/antigravity-data/learn/FluxGate/docs/stage8-multicloud-models.md)）：

1. **云厂商与协议解耦 + 原生 Azure OpenAI 适配器（[006_stage8_multicloud_models.sql](file:///d:/antigravity-data/learn/FluxGate/migrations/006_stage8_multicloud_models.sql)、[azure_openai.go](file:///d:/antigravity-data/learn/FluxGate/internal/adaptor/azure_openai.go)）**
   - `channels` 增加 `vendor`（`azure` / `cmcc` / `private` / `openai` / `anthropic` / `deepseek` / `openai_compat`）、`region` 与 `api_version`。
   - 新增 `azure_openai` Adaptor，支持 `/openai/deployments/{deployment}/chat/completions?api-version=...` 与 `api-key` 鉴权，并复用 `BuildUpstreamURL`/`ApplyUpstreamAuth` 覆盖全模态端点与末尾 `/v1` 去重。
2. **控制面测活、模型同步与目录聚合（[control/multicloud.go](file:///d:/antigravity-data/learn/FluxGate/internal/control/multicloud.go)）**
   - 新增 `GET /api/admin/models`（聚合 18+ 种子及自定义模型元数据、定价、多云渠道绑定与 P2C/EWMA/熔断实时状态）、`POST /api/admin/channels/{id}/test`（主动测活）与 `POST /api/admin/channels/{id}/fetch-models`（上游模型发现与热合并）。
3. **控制台 `/models` 与多云 `/channels`（[models/page.tsx](file:///d:/antigravity-data/learn/FluxGate/web/src/app/models/page.tsx)、[channels/page.tsx](file:///d:/antigravity-data/learn/FluxGate/web/src/app/channels/page.tsx)）**
   - 新增 **「模型管理」** 专属页面（能力标签、逻辑名 → 云厂商上游名映射高亮、一键绑定云渠道），`/channels` 增加微软云 Azure / 中国移动云 MaaS / 私有云 vLLM 一键模板、可视化 `model_mapping` 编辑器与实时测活/模型同步弹窗（完整适配亮色与暗黑双主题）。
