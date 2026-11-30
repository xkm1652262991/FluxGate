SET NAMES utf8mb4;

-- 1. 企业租户表
CREATE TABLE IF NOT EXISTS tenants (
    id            BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    name          VARCHAR(64)     NOT NULL COMMENT '租户/工作空间名称',
    tier_group    VARCHAR(32)     NOT NULL DEFAULT 'default' COMMENT '路由分组(default/vip/enterprise)',
    status        TINYINT         NOT NULL DEFAULT 1 COMMENT '1:启用 2:冻结',
    total_quota   BIGINT          NOT NULL DEFAULT 0 COMMENT '累计授信总额度(micro_quota)',
    used_quota    BIGINT          NOT NULL DEFAULT 0 COMMENT '已结算消耗额度(由账单消费者幂等累加)',
    rpm_limit          INT             NOT NULL DEFAULT 600 COMMENT '租户级每分钟请求上限',
    tpm_limit          INT             NOT NULL DEFAULT 500000 COMMENT '租户级每分钟Token上限',
    max_inflight       INT             NOT NULL DEFAULT 50 COMMENT '租户级最大并发活跃流数',
    budget_period      VARCHAR(16)     NOT NULL DEFAULT 'none' COMMENT '周期预算类型: none | daily | monthly',
    budget_limit_quota BIGINT          NOT NULL DEFAULT 0 COMMENT '单周期预算上限(micro_quota)',
    budget_used_quota  BIGINT          NOT NULL DEFAULT 0 COMMENT '当前窗口已结算消耗(micro_quota)',
    budget_period_key  VARCHAR(16)     NOT NULL DEFAULT '' COMMENT '当前自然窗口(YYYYMMDD或YYYYMM)',
    created_at         DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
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
    key_cipher      TEXT            NULL     COMMENT 'AES-256-GCM加密后的完整API Key(仅管理员显式查看/复制时解密)',
    status          TINYINT         NOT NULL DEFAULT 1 COMMENT '1:启用 2:禁用',
    quota_limit     BIGINT          NOT NULL DEFAULT -1 COMMENT '-1:不限(共享租户池) >=0:子配额上限',
    used_quota      BIGINT          NOT NULL DEFAULT 0 COMMENT '该Key累计已结算消耗',
    allowed_models  JSON            NULL COMMENT '允许访问的模型白名单, NULL表示不限',
    rpm_limit          INT             NOT NULL DEFAULT 120,
    tpm_limit          INT             NOT NULL DEFAULT 100000,
    max_inflight       INT             NOT NULL DEFAULT 20,
    budget_period      VARCHAR(16)     NOT NULL DEFAULT 'none' COMMENT '周期预算类型: none | daily | monthly',
    budget_limit_quota BIGINT          NOT NULL DEFAULT 0 COMMENT '单周期预算上限(micro_quota)',
    budget_used_quota  BIGINT          NOT NULL DEFAULT 0 COMMENT '当前窗口已结算消耗(micro_quota)',
    budget_period_key  VARCHAR(16)     NOT NULL DEFAULT '' COMMENT '当前自然窗口(YYYYMMDD或YYYYMM)',
    expires_at         DATETIME(3)     NULL,
    created_at      DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    updated_at      DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    UNIQUE KEY uk_key_hash (key_hash),
    KEY idx_tenant_id (tenant_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- 3. 外部云厂商凭证池表 (Stage 9A)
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

-- 4. 上游供应商渠道表
CREATE TABLE IF NOT EXISTS channels (
    id              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    name            VARCHAR(64)     NOT NULL,
    credential_id   BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '关联的外部凭证池ID(0表示独立内联密钥)',
    vendor          VARCHAR(32)     NOT NULL DEFAULT 'openai_compat' COMMENT '云厂商/部署形态: azure | cmcc | private | openai | anthropic | deepseek | openai_compat',
    region          VARCHAR(64)     NOT NULL DEFAULT '' COMMENT '所属区域或私有集群标识',
    api_version     VARCHAR(32)     NOT NULL DEFAULT '' COMMENT '上游协议版本(Azure OpenAI 必填如 2024-10-21)',
    provider_type   VARCHAR(32)     NOT NULL COMMENT 'openai | azure_openai | anthropic | mock',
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
    updated_at      DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    KEY idx_channels_credential_id (credential_id)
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
    endpoint           VARCHAR(64)     NOT NULL DEFAULT '/v1/chat/completions' COMMENT '请求入口路径',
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
    finish_status      VARCHAR(32)     NOT NULL COMMENT 'ok|client_canceled|upstream_error|rejected|reconciled',
    error_code         VARCHAR(64)     NOT NULL DEFAULT '',
    error_detail       VARCHAR(1024)   NOT NULL DEFAULT '' COMMENT '脱敏错误详情',
    request_summary    VARCHAR(1024)   NOT NULL DEFAULT '' COMMENT '脱敏请求摘要',
    response_summary   VARCHAR(1024)   NOT NULL DEFAULT '' COMMENT '脱敏响应摘要',
    attempts_json      JSON            NULL COMMENT '上游多渠道重试与故障转移轨迹',
    created_at         DATETIME(3)     NOT NULL,
    UNIQUE KEY uk_request_id (request_id),
    KEY idx_created_at (created_at),
    KEY idx_tenant_created (tenant_id, created_at),
    KEY idx_channel_created (channel_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- 7. 动态模型计费与目录表 (Stage 6A + Stage 8)
CREATE TABLE IF NOT EXISTS model_pricings (
    id                    BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    model                 VARCHAR(128)    NOT NULL COMMENT '模型标识(小写匹配)',
    model_type            VARCHAR(32)     NOT NULL DEFAULT 'chat' COMMENT 'chat | embedding | rerank | image | audio_tts | audio_stt',
    display_name          VARCHAR(128)    NOT NULL DEFAULT '' COMMENT '控制台展示名称',
    provider_owner        VARCHAR(64)     NOT NULL DEFAULT '' COMMENT '模型归属方',
    context_window        INT             NOT NULL DEFAULT 0 COMMENT '上下文窗口大小(tokens)',
    capabilities          VARCHAR(255)    NOT NULL DEFAULT '' COMMENT '能力标签(逗号分隔)',
    description           VARCHAR(512)    NOT NULL DEFAULT '' COMMENT '模型说明与适用场景',
    input_micro_per_1k    BIGINT          NOT NULL DEFAULT 500 COMMENT '每1K输入Token/字符/秒消耗micro_quota',
    output_micro_per_1k   BIGINT          NOT NULL DEFAULT 1500 COMMENT '每1K输出Token消耗micro_quota',
    cached_input_micro_1k BIGINT          NOT NULL DEFAULT 250 COMMENT '命中Prompt Cache每1K输入Token消耗micro_quota',
    per_call_micro        BIGINT          NOT NULL DEFAULT 0 COMMENT '按次或按张基础费(micro_quota)',
    status                TINYINT         NOT NULL DEFAULT 1 COMMENT '1:启用 2:禁用',
    updated_at            DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    UNIQUE KEY uk_model (model),
    KEY idx_model_type_status (model_type, status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

INSERT IGNORE INTO model_pricings (model, model_type, display_name, provider_owner, context_window, capabilities, description, input_micro_per_1k, output_micro_per_1k, cached_input_micro_1k, per_call_micro, status) VALUES
('gpt-4o',                 'chat',      'GPT-4o',                 'OpenAI',    128000, 'chat,stream,vision,tools,json',     '通用多模态旗舰模型，适合复杂推理与跨模态理解（微软云 Azure / OpenAI 主力部署）', 1250,  5000, 625,   0,     1),
('gpt-4o-mini',            'chat',      'GPT-4o Mini',            'OpenAI',    128000, 'chat,stream,vision,tools,json',     '高性价比轻量多模态模型，适合客服、摘要与高并发分类路由',                         75,    300,  38,    0,     1),
('deepseek-chat',          'chat',      'DeepSeek Chat (V3)',     'DeepSeek',  128000, 'chat,stream,tools,json',            '中文与代码生成高性价比模型，支持移动云 MaaS 与私有化部署',                         135,   550,  35,    0,     1),
('deepseek-reasoner',      'chat',      'DeepSeek Reasoner (R1)', 'DeepSeek',  128000, 'chat,stream,reasoning',             '强推理思维链模型，支持 <think> / reasoning_content 透明流式透传',                 275,   1100, 70,    0,     1),
('claude-3-5-sonnet',      'chat',      'Claude 3.5 Sonnet',      'Anthropic', 200000, 'chat,stream,vision,tools',          '工程编码与长文本写作标杆，支持原生 /v1/messages 与 OpenAI 协议互转',              1500,  7500, 150,   0,     1),
('text-embedding-3-small', 'embedding', 'Text Embedding 3 Small', 'OpenAI',    8191,   'embedding',                         '轻量向量化模型，支持 Azure / OpenAI / 私有网关统一向量检索',                       10,    0,    10,    0,     1),
('bge-reranker-v2-m3',     'rerank',    'BGE Reranker v2 M3',     'BAAI',      8192,   'rerank',                            '多语种 RAG 精排模型，适合知识库文档二次打分重排',                                  25,    0,    25,    0,     1),
('dall-e-3',               'image',     'DALL-E 3',               'OpenAI',    0,      'image_gen',                         '高质量文本生图模型，按次固定扣费并支持微软云 Azure 镜像部署',                      0,     0,    0,     20000, 1),
('gpt-image-1',            'image',     'GPT Image 1',            'OpenAI',    0,      'image_gen',                         '新一代图像生成与指令编辑模型，按次计费',                                           0,     0,    0,     20000, 1),
('tts-1',                  'audio_tts', 'TTS-1',                  'OpenAI',    0,      'audio_tts',                         '低延迟实时语音合成（MP3/WAV），按千字符近似输入量结算',                            7500,  0,    7500,  0,     1),
('tts-1-hd',               'audio_tts', 'TTS-1 HD',               'OpenAI',    0,      'audio_tts',                         '高保真播报级语音合成模型',                                                         15000, 0,    15000, 0,     1),
('whisper-1',              'audio_stt', 'Whisper-1',              'OpenAI',    0,      'audio_stt',                         '多语种高精度语音转文字识别模型',                                                   50000, 0,    50000, 0,     1),
('qwen-max',               'chat',      '通义千问 Qwen-Max',      'Qwen',      128000, 'chat,stream,tools,json',            '中文旗舰商用大模型，移动云 / 政企专有云常用接入型号',                              1000,  3000, 500,   0,     1),
('qwen2.5-72b-instruct',   'chat',      'Qwen2.5-72B Instruct',   'Qwen',      128000, 'chat,stream,tools,json',            '开源旗舰千问模型，常通过 vLLM/SGLang 部署于企业私有 GPU 集群',                   160,   480,  80,    0,     1),
('deepseek-v3',            'chat',      'DeepSeek-V3 (标准别名)', 'DeepSeek',  128000, 'chat,stream,tools,json',            'DeepSeek-V3 标准化逻辑模型，可通过渠道 model_mapping 映射至云厂商内部 ID',        135,   550,  35,    0,     1),
('deepseek-r1',            'chat',      'DeepSeek-R1 (标准别名)', 'DeepSeek',  128000, 'chat,stream,reasoning',             'DeepSeek-R1 标准化逻辑模型，适用于微软云/移动云/私有云统一调用',                    275,   1100, 70,    0,     1),
('glm-4-plus',             'chat',      '智谱 GLM-4-Plus',        'Zhipu',     128000, 'chat,stream,tools,json',            '国内政务/运营商 MaaS 常见商用通用模型',                                            500,   500,  250,   0,     1),
('bge-m3',                 'embedding', 'BGE-M3 多语种向量',      'BAAI',      8192,   'embedding',                         '私有化 RAG 默认开源多语种密集+稀疏检索向量模型',                                   12,    0,    12,    0,     1);

-- 8. 主动告警规则与历史事件表 (Stage 7B)
CREATE TABLE IF NOT EXISTS alert_rules (
    id              BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    name            VARCHAR(128)    NOT NULL COMMENT '告警规则名称',
    rule_type       VARCHAR(32)     NOT NULL COMMENT 'breaker_open | error_rate | budget_threshold',
    threshold_value INT             NOT NULL DEFAULT 1 COMMENT '阈值',
    cooldown_sec    INT             NOT NULL DEFAULT 300 COMMENT '冷却秒数',
    webhook_type    VARCHAR(32)     NOT NULL DEFAULT 'generic' COMMENT 'feishu | dingtalk | wecom | generic',
    webhook_url     VARCHAR(512)    NOT NULL DEFAULT '' COMMENT 'Webhook地址',
    enabled         TINYINT(1)      NOT NULL DEFAULT 1,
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
    severity        VARCHAR(16)     NOT NULL DEFAULT 'warning',
    dedup_key       VARCHAR(128)    NOT NULL DEFAULT '',
    title           VARCHAR(255)    NOT NULL,
    message         VARCHAR(2048)   NOT NULL,
    webhook_status  VARCHAR(32)     NOT NULL DEFAULT 'skipped',
    webhook_error   VARCHAR(512)    NOT NULL DEFAULT '',
    created_at      DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
    KEY idx_alert_created (created_at),
    KEY idx_alert_rule_created (rule_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- Idempotent seed: default workspace (100 USD = 50,000,000 micro_quota)
INSERT IGNORE INTO tenants (id, name, tier_group, status, total_quota, used_quota, rpm_limit, tpm_limit, max_inflight)
VALUES (1, 'Default Workspace', 'default', 1, 50000000, 0, 600, 500000, 50);

INSERT IGNORE INTO quota_ledger (request_id, tenant_id, api_key_id, event_type, delta_quota, prompt_tokens, completion_tokens)
VALUES ('00000000-0000-7000-8000-000000000001', 1, 0, 2, 50000000, 0, 0);
