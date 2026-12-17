SET NAMES utf8mb4;

-- Stage 7A: Idempotently add periodic daily/monthly budget auto-reset columns for tenants and API keys
SET @col_t_bp := (SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'tenants' AND column_name = 'budget_period');
SET @sql_t_bp := IF(@col_t_bp = 0, 'ALTER TABLE tenants ADD COLUMN budget_period VARCHAR(16) NOT NULL DEFAULT ''none'' COMMENT ''周期预算类型: none | daily | monthly'' AFTER max_inflight', 'SELECT 1');
PREPARE stmt FROM @sql_t_bp; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col_t_bl := (SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'tenants' AND column_name = 'budget_limit_quota');
SET @sql_t_bl := IF(@col_t_bl = 0, 'ALTER TABLE tenants ADD COLUMN budget_limit_quota BIGINT NOT NULL DEFAULT 0 COMMENT ''单周期预算上限(micro_quota, <=0表示不限制)'' AFTER budget_period', 'SELECT 1');
PREPARE stmt FROM @sql_t_bl; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col_t_bu := (SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'tenants' AND column_name = 'budget_used_quota');
SET @sql_t_bu := IF(@col_t_bu = 0, 'ALTER TABLE tenants ADD COLUMN budget_used_quota BIGINT NOT NULL DEFAULT 0 COMMENT ''当前记录窗口已结算消耗(micro_quota)'' AFTER budget_limit_quota', 'SELECT 1');
PREPARE stmt FROM @sql_t_bu; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col_t_bk := (SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'tenants' AND column_name = 'budget_period_key');
SET @sql_t_bk := IF(@col_t_bk = 0, 'ALTER TABLE tenants ADD COLUMN budget_period_key VARCHAR(16) NOT NULL DEFAULT '''' COMMENT ''当前记录窗口(YYYYMMDD或YYYYMM)'' AFTER budget_used_quota', 'SELECT 1');
PREPARE stmt FROM @sql_t_bk; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col_k_bp := (SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'api_keys' AND column_name = 'budget_period');
SET @sql_k_bp := IF(@col_k_bp = 0, 'ALTER TABLE api_keys ADD COLUMN budget_period VARCHAR(16) NOT NULL DEFAULT ''none'' COMMENT ''周期预算类型: none | daily | monthly'' AFTER max_inflight', 'SELECT 1');
PREPARE stmt FROM @sql_k_bp; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col_k_bl := (SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'api_keys' AND column_name = 'budget_limit_quota');
SET @sql_k_bl := IF(@col_k_bl = 0, 'ALTER TABLE api_keys ADD COLUMN budget_limit_quota BIGINT NOT NULL DEFAULT 0 COMMENT ''单周期预算上限(micro_quota, <=0表示不限制)'' AFTER budget_period', 'SELECT 1');
PREPARE stmt FROM @sql_k_bl; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col_k_bu := (SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'api_keys' AND column_name = 'budget_used_quota');
SET @sql_k_bu := IF(@col_k_bu = 0, 'ALTER TABLE api_keys ADD COLUMN budget_used_quota BIGINT NOT NULL DEFAULT 0 COMMENT ''当前记录窗口已结算消耗(micro_quota)'' AFTER budget_limit_quota', 'SELECT 1');
PREPARE stmt FROM @sql_k_bu; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col_k_bk := (SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'api_keys' AND column_name = 'budget_period_key');
SET @sql_k_bk := IF(@col_k_bk = 0, 'ALTER TABLE api_keys ADD COLUMN budget_period_key VARCHAR(16) NOT NULL DEFAULT '''' COMMENT ''当前记录窗口(YYYYMMDD或YYYYMM)'' AFTER budget_used_quota', 'SELECT 1');
PREPARE stmt FROM @sql_k_bk; EXECUTE stmt; DEALLOCATE PREPARE stmt;
