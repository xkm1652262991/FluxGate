SET NAMES utf8mb4;

-- Stage 9A: Standalone External Provider Credentials Pool + channel.credential_id linkage

CREATE TABLE IF NOT EXISTS provider_credentials (
    id              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    name            VARCHAR(128)    NOT NULL COMMENT '外部凭证名称(全局唯一)',
    vendor          VARCHAR(32)     NOT NULL DEFAULT 'openai_compat' COMMENT 'azure | cmcc | private | openai | anthropic | deepseek | openai_compat',
    provider_type   VARCHAR(32)     NOT NULL DEFAULT 'openai' COMMENT 'openai | azure_openai | anthropic | mock',
    region          VARCHAR(64)     NOT NULL DEFAULT '' COMMENT '区域/资源池标识',
    base_url        VARCHAR(255)    NOT NULL COMMENT '默认接口Base URL',
    api_version     VARCHAR(32)     NOT NULL DEFAULT '' COMMENT 'Azure OpenAI api-version',
    api_key_cipher  TEXT            NOT NULL COMMENT 'AES-256-GCM 加密后的外部厂商API Key',
    key_masked      VARCHAR(64)     NOT NULL DEFAULT '' COMMENT '脱敏展示指纹',
    extra_headers   JSON            NULL     COMMENT '附加请求头键值对 JSON',
    status          TINYINT         NOT NULL DEFAULT 1 COMMENT '1:启用 2:停用',
    remark          VARCHAR(255)    NOT NULL DEFAULT '' COMMENT '备注说明',
    created_at      DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at      DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    UNIQUE KEY uk_cred_name (name),
    KEY idx_cred_vendor_status (vendor, status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

SET @col_cred_id := (
    SELECT COUNT(*) FROM information_schema.columns
    WHERE table_schema = DATABASE() AND table_name = 'channels' AND column_name = 'credential_id'
);
SET @sql_cred_id := IF(
    @col_cred_id = 0,
    'ALTER TABLE channels ADD COLUMN credential_id BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT ''关联的外部凭证池ID(0表示独立内联密钥)'' AFTER name',
    'SELECT 1'
);
PREPARE stmt_cred_id FROM @sql_cred_id;
EXECUTE stmt_cred_id;
DEALLOCATE PREPARE stmt_cred_id;

SET @idx_cred_id := (
    SELECT COUNT(*) FROM information_schema.statistics
    WHERE table_schema = DATABASE() AND table_name = 'channels' AND index_name = 'idx_channels_credential_id'
);
SET @sql_idx_cred := IF(
    @idx_cred_id = 0,
    'ALTER TABLE channels ADD KEY idx_channels_credential_id (credential_id)',
    'SELECT 1'
);
PREPARE stmt_idx_cred FROM @sql_idx_cred;
EXECUTE stmt_idx_cred;
DEALLOCATE PREPARE stmt_idx_cred;
