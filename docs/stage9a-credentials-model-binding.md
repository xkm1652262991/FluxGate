# FluxGate Stage 9A：外部凭证池、一站式模型注册绑定与密钥权限闭环

> **所属阶段**：`Stage 9A`（主设计基线 `v1.1`）  
> **前置方案**：[platform-design.md](file:///d:/antigravity-data/learn/FluxGate/docs/platform-design.md) · [stage8-multicloud-models.md](file:///d:/antigravity-data/learn/FluxGate/docs/stage8-multicloud-models.md)  
> **涉及迁移**：[008_stage9a_credentials.sql](file:///d:/antigravity-data/learn/FluxGate/migrations/008_stage9a_credentials.sql) · [001_init_schema.sql](file:///d:/antigravity-data/learn/FluxGate/migrations/001_init_schema.sql)

---

## 一、Stage 9A 解决的核心痛点

对照企业网关建设实践与 **LiteLLM Proxy** 基础能力，Stage 8B 存在以下三处核心缺口：

1. **外部厂商 Key 与渠道强耦合**：此前向微软云 Azure、中国移动云 MaaS、私有云 vLLM 接入多个模型或区域时，同一套云厂商账号密钥需在各渠道重复配置，更换 Key 时无法单点轮换同步。
2. **模型注册与绑定外部 Key 割裂**：在 `/models` 新建模型仅写入 `model_pricings` 字典，运维还需要切换到 `/channels` 再创建/编辑渠道才能使模型可路由。
3. **虚拟 Key 模型白名单与有效期缺少控制台闭环**：`api_keys.allowed_models` 与 `api_keys.expires_at` 虽已在代理鉴权链支持拦截，但 `/tenants` 控制台尚未暴露可视化配置入口与实时验权工具。

Stage 9A 围绕上述三点完成全栈闭环交付。

---

## 二、数据库设计与实体扩展

### 2.1. 新增 `provider_credentials` 外部凭证表

位于 [008_stage9a_credentials.sql](file:///d:/antigravity-data/learn/FluxGate/migrations/008_stage9a_credentials.sql)：

- **核心字段**：`id`, `name`, `vendor`, `provider_type`, `region`, `base_url`, `api_version`, `api_key_cipher` (AES-256-GCM), `key_masked`, `extra_headers` (`JSON`), `status` (`1` 启用 / `2` 停用), `remark`, `created_at`, `updated_at`。
- **渠道关联字段**：`channels` 表新增 `credential_id`（`BIGINT UNSIGNED NOT NULL DEFAULT 0` + `idx_channels_credential_id`）。
- **引用安全约束**：
  - 修改 `provider_credentials` 时（[mysql/credentials.go](file:///d:/antigravity-data/learn/FluxGate/internal/repo/mysql/credentials.go) 与 [memory/credentials.go](file:///d:/antigravity-data/learn/FluxGate/internal/repo/memory/credentials.go)），事务/锁内自动同步更新所有 `credential_id = id` 渠道的 `vendor`、`provider_type`、`region`、`base_url`、`api_version`、`api_key_cipher`，并通知 Redis 广播刷新路由缓存。
  - 删除 `provider_credentials` 时若仍有渠道引用（`COUNT(*) > 0`），后端拒绝删除并返回业务冲突提示。
- **自定义请求头注入**：[azure_openai.go](file:///d:/antigravity-data/learn/FluxGate/internal/adaptor/azure_openai.go) 中的 `ApplyUpstreamAuth` 在写入 `api-key` / `x-api-key` / `Authorization: Bearer` 之前，先注入关联凭证的 `extra_headers`（自动跳过 `Host` 与 `Content-Length`）。
- **Bug 修复**：同步修正内存存储 [memory/store.go](file:///d:/antigravity-data/learn/FluxGate/internal/repo/memory/store.go) 中 `apiKeyRepoView.Update` 未能清空 `ExpiresAt = nil` 的问题。

---

## 三、控制面 REST API 契约

全部接口实现于 [credentials.go](file:///d:/antigravity-data/learn/FluxGate/internal/control/credentials.go) 与 [handler.go](file:///d:/antigravity-data/learn/FluxGate/internal/control/handler.go)：

| 端点 | 方法 | 能力说明 |
| :--- | :--- | :--- |
| `/api/admin/credentials` | `GET` | 列出外部凭证（仅返回 `key_masked`），并实时聚合每个凭证的 `channel_count`、`model_count` 与 `bound_models` |
| `/api/admin/credentials` | `POST` | 新建外部凭证并加密存储 `api_key` 与 `extra_headers` |
| `/api/admin/credentials/{id}` | `PATCH` | 更新凭证信息（`api_key` 留空保持原密文），自动同步至关联渠道并失效路由缓存 |
| `/api/admin/credentials/{id}` | `DELETE` | 删除外部凭证（存在关联渠道时拒绝删除） |
| `/api/admin/credentials/{id}/reveal` | `POST` | 管理员显式解密查看外部凭证完整明文密钥 |
| `/api/admin/credentials/{id}/test` | `POST` | 使用外部凭证即时发起上游连通性探测（复用共享 `probeChannelConnectivity`） |
| `/api/admin/models/register` | `POST` | 一站式模型注册与绑定，支持 `binding_mode`: `credential` / `new_credential` / `existing_channel` / `none` |
| `/api/admin/api-keys/{id}/test-access` | `POST` | 实时计算虚拟密钥在当前租户分组与白名单/有效期约束下的可用模型清单与拦截原因 |

### 一站式注册绑定模式（`POST /api/admin/models/register`）

- **`credential`（复用外部凭证库 Key）**：校验目标 `provider_credentials`，自动创建一个关联 `credential_id` 的渠道承载该模型与可选 `model_mapping` 别名。
- **`new_credential`（现场录入新外部 Key）**：先将新外部 Key 持久化入 `provider_credentials`，再自动建渠道并绑定 `model`（及 `upstream_model` 映射）。
- **`existing_channel`（绑定已有渠道）**：在保留渠道原有模型与映射前提下，原子追加当前 `model` 与别名并重建 `channel_abilities`。
- **`none`（仅注册目录）**：仅保存 `model_pricings` 元数据与微配额单价。

### 渠道关联与密钥清除契约

- `POST /api/admin/channels` / `PATCH /api/admin/channels/{id}` 新增 `credential_id`：传入非零 `credential_id` 时继承凭证的云厂商、协议、地址与加密密钥；`PATCH` 显式传入 `credential_id: 0` 时解绑凭证回归渠道独立密钥。
- `POST /api/admin/api-keys` / `PATCH /api/admin/api-keys/{id}` 支持 `allowed_models`（传入空数组恢复全模型放行）、`expires_at`（RFC3339）与 `clear_expires_at: true`（清空为永不过期）。

---

## 四、控制台 UI 交付页面（支持亮色 / 暗黑双主题）

1. **`/credentials`（[credentials/page.tsx](file:///d:/antigravity-data/learn/FluxGate/web/src/app/credentials/page.tsx)）**：外部凭证总览 KPI 卡片、云厂商筛选、Key 明文查看/一键复制、自定义 `extra_headers` KV 编辑器、行内测活、编辑同步提示及引用保护删除。
2. **`/models`（[models/page.tsx](file:///d:/antigravity-data/learn/FluxGate/web/src/app/models/page.tsx)）**：改造「新增 / 注册模型」为一体化弹窗，支持四种外部 Key / 渠道绑定模式，并在目录卡片渠道标签上展示关联的外部凭证徽标。
3. **`/channels`（[channels/page.tsx](file:///d:/antigravity-data/learn/FluxGate/web/src/app/channels/page.tsx)）**：展示渠道关联的外部凭证徽标与自定义请求头数量；在新增/编辑弹窗支持切换「引用外部凭证库」与「渠道独立内联密钥」。
4. **`/tenants`（[tenants/page.tsx](file:///d:/antigravity-data/learn/FluxGate/web/src/app/tenants/page.tsx)）**：密钥列表展示白名单范围与过期状态，新建与编辑弹窗提供多选模型芯片与快捷有效期设置（永不过期 / 7天 / 30天 / 90天），新增行内「验权」弹窗展示实时放行与拦截模型。

---

## 五、端到端测试覆盖

- 集成测试 [e2e_stage9a_test.go](file:///d:/antigravity-data/learn/FluxGate/internal/server/e2e_stage9a_test.go)（`TestStage9ACredentialsModelBindingAndKeyAccessControl`）验证：
  - 创建含 `extra_headers` 的外部凭证；
  - `POST /api/admin/models/register` 分别测试 `credential` 与 `new_credential` 绑定模式及加密凭证继承；
  - 修改外部凭证 `APIKey` 与 `extra_headers` 自动传播到已关联渠道并在数据面请求生效；
  - 仍被渠道引用时拒绝删除凭证，解绑渠道后允许删除；
  - 虚拟 Key `allowed_models` 拦截未授权模型返回 `403`，修改白名单、设置过期（`401`）与 `clear_expires_at` 后 `/test-access` 及真实调用全链通过。
