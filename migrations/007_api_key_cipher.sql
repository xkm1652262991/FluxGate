SET NAMES utf8mb4;

-- Stage 8B: Store AES-256-GCM encrypted copy of client API keys so administrators can reveal/copy keys safely
SET @col_key_cipher := (
    SELECT COUNT(*) FROM information_schema.columns
    WHERE table_schema = DATABASE() AND table_name = 'api_keys' AND column_name = 'key_cipher'
);
SET @sql_key_cipher := IF(
    @col_key_cipher = 0,
    'ALTER TABLE api_keys ADD COLUMN key_cipher TEXT NULL COMMENT ''AES-256-GCM加密后的完整API Key(仅管理员显式查看/复制时解密)'' AFTER key_hash',
    'SELECT 1'
);
PREPARE stmt_key_cipher FROM @sql_key_cipher;
EXECUTE stmt_key_cipher;
DEALLOCATE PREPARE stmt_key_cipher;
