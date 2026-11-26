SET NAMES utf8mb4;

-- 1. 企业租户表
CREATE TABLE IF NOT EXISTS tenants (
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
CREATE TABLE IF NOT EXISTS api_keys (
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
CREATE TABLE IF NOT EXISTS channels (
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
CREATE TABLE IF NOT EXISTS channel_abilities (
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
CREATE TABLE IF NOT EXISTS quota_ledger (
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
CREATE TABLE IF NOT EXISTS usage_logs (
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

-- Idempotent seed: default workspace (100 USD = 50,000,000 micro_quota)
INSERT IGNORE INTO tenants (id, name, tier_group, status, total_quota, used_quota, rpm_limit, tpm_limit, max_inflight)
VALUES (1, 'Default Workspace', 'default', 1, 50000000, 0, 600, 500000, 50);

INSERT IGNORE INTO quota_ledger (request_id, tenant_id, api_key_id, event_type, delta_quota, prompt_tokens, completion_tokens)
VALUES ('00000000-0000-7000-8000-000000000001', 1, 0, 2, 50000000, 0, 0);
