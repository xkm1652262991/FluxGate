SET NAMES utf8mb4;

-- Stage 7B: Idempotently add request trace inspector columns and built-in Webhook alerting tables
SET @col_ul_ep := (SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'usage_logs' AND column_name = 'endpoint');
SET @sql_ul_ep := IF(@col_ul_ep = 0, 'ALTER TABLE usage_logs ADD COLUMN endpoint VARCHAR(64) NOT NULL DEFAULT ''/v1/chat/completions'' COMMENT ''请求入口路径'' AFTER api_key_id', 'SELECT 1');
PREPARE stmt FROM @sql_ul_ep; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col_ul_ed := (SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'usage_logs' AND column_name = 'error_detail');
SET @sql_ul_ed := IF(@col_ul_ed = 0, 'ALTER TABLE usage_logs ADD COLUMN error_detail VARCHAR(1024) NOT NULL DEFAULT '''' COMMENT ''脱敏错误详情或上游原始报错片段'' AFTER error_code', 'SELECT 1');
PREPARE stmt FROM @sql_ul_ed; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col_ul_rs := (SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'usage_logs' AND column_name = 'request_summary');
SET @sql_ul_rs := IF(@col_ul_rs = 0, 'ALTER TABLE usage_logs ADD COLUMN request_summary VARCHAR(1024) NOT NULL DEFAULT '''' COMMENT ''脱敏请求摘要'' AFTER error_detail', 'SELECT 1');
PREPARE stmt FROM @sql_ul_rs; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col_ul_resp := (SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'usage_logs' AND column_name = 'response_summary');
SET @sql_ul_resp := IF(@col_ul_resp = 0, 'ALTER TABLE usage_logs ADD COLUMN response_summary VARCHAR(1024) NOT NULL DEFAULT '''' COMMENT ''脱敏响应摘要'' AFTER request_summary', 'SELECT 1');
PREPARE stmt FROM @sql_ul_resp; EXECUTE stmt; DEALLOCATE PREPARE stmt;

SET @col_ul_att := (SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'usage_logs' AND column_name = 'attempts_json');
SET @sql_ul_att := IF(@col_ul_att = 0, 'ALTER TABLE usage_logs ADD COLUMN attempts_json JSON NULL COMMENT ''上游多渠道重试与故障转移轨迹'' AFTER response_summary', 'SELECT 1');
PREPARE stmt FROM @sql_ul_att; EXECUTE stmt; DEALLOCATE PREPARE stmt;

CREATE TABLE IF NOT EXISTS alert_rules (
    id              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    name            VARCHAR(128)    NOT NULL COMMENT '告警规则名称',
    rule_type       VARCHAR(32)     NOT NULL COMMENT 'breaker_open | error_rate | budget_threshold',
    threshold_value INT             NOT NULL DEFAULT 1 COMMENT '阈值(熔断数/错误率%/预算占比%)',
    cooldown_sec    INT             NOT NULL DEFAULT 300 COMMENT '同目标防风暴冷却时间(秒)',
    webhook_type    VARCHAR(32)     NOT NULL DEFAULT 'generic' COMMENT 'feishu | dingtalk | wecom | generic',
    webhook_url     VARCHAR(512)    NOT NULL DEFAULT '' COMMENT '机器人Webhook回调地址(留空仅控制台记录)',
    enabled         TINYINT(1)      NOT NULL DEFAULT 1 COMMENT '1:启用 0:暂停',
    created_at      DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at      DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    KEY idx_rule_type_enabled (rule_type, enabled)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

INSERT IGNORE INTO alert_rules (id, name, rule_type, threshold_value, cooldown_sec, webhook_type, webhook_url, enabled) VALUES
(1, '渠道熔断与限流隔离告警',   'breaker_open',     1,  300, 'feishu',  '', 1),
(2, '全局上游 5xx 错误率告警',  'error_rate',       20, 300, 'generic', '', 1),
(3, '租户配额或周期预算超 80% 预警', 'budget_threshold', 80, 600, 'feishu',  '', 1);

CREATE TABLE IF NOT EXISTS alert_events (
    id              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    rule_id         BIGINT UNSIGNED NOT NULL DEFAULT 0,
    rule_name       VARCHAR(128)    NOT NULL DEFAULT '',
    rule_type       VARCHAR(32)     NOT NULL,
    severity        VARCHAR(16)     NOT NULL DEFAULT 'warning' COMMENT 'info | warning | critical',
    dedup_key       VARCHAR(128)    NOT NULL DEFAULT '',
    title           VARCHAR(255)    NOT NULL,
    message         VARCHAR(2048)   NOT NULL,
    webhook_status  VARCHAR(32)     NOT NULL DEFAULT 'skipped' COMMENT 'skipped | sent | failed',
    webhook_error   VARCHAR(512)    NOT NULL DEFAULT '',
    created_at      DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    KEY idx_alert_created (created_at),
    KEY idx_alert_rule_created (rule_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
