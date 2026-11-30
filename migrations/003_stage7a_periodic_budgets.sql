SET NAMES utf8mb4;

-- Stage 7A: Periodic daily/monthly budget auto-reset for tenants and API keys
ALTER TABLE tenants
    ADD COLUMN budget_period VARCHAR(16) NOT NULL DEFAULT 'none' COMMENT '周期预算类型: none | daily | monthly' AFTER max_inflight,
    ADD COLUMN budget_limit_quota BIGINT NOT NULL DEFAULT 0 COMMENT '单周期预算上限(micro_quota, <=0表示不限制)' AFTER budget_period,
    ADD COLUMN budget_used_quota BIGINT NOT NULL DEFAULT 0 COMMENT '当前记录窗口已结算消耗(micro_quota)' AFTER budget_limit_quota,
    ADD COLUMN budget_period_key VARCHAR(16) NOT NULL DEFAULT '' COMMENT '当前记录窗口(YYYYMMDD或YYYYMM)' AFTER budget_used_quota;

ALTER TABLE api_keys
    ADD COLUMN budget_period VARCHAR(16) NOT NULL DEFAULT 'none' COMMENT '周期预算类型: none | daily | monthly' AFTER max_inflight,
    ADD COLUMN budget_limit_quota BIGINT NOT NULL DEFAULT 0 COMMENT '单周期预算上限(micro_quota, <=0表示不限制)' AFTER budget_period,
    ADD COLUMN budget_used_quota BIGINT NOT NULL DEFAULT 0 COMMENT '当前记录窗口已结算消耗(micro_quota)' AFTER budget_limit_quota,
    ADD COLUMN budget_period_key VARCHAR(16) NOT NULL DEFAULT '' COMMENT '当前记录窗口(YYYYMMDD或YYYYMM)' AFTER budget_used_quota;
