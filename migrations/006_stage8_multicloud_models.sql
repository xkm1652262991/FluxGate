SET NAMES utf8mb4;

-- Stage 8: Multi-cloud channel vendor/region/api_version metadata + enterprise Model Catalog metadata

-- 1. Idempotently extend channels table with vendor, region, api_version
SET @col_vendor := (
    SELECT COUNT(*) FROM information_schema.columns
    WHERE table_schema = DATABASE() AND table_name = 'channels' AND column_name = 'vendor'
);
SET @sql_vendor := IF(
    @col_vendor = 0,
    'ALTER TABLE channels ADD COLUMN vendor VARCHAR(32) NOT NULL DEFAULT ''openai_compat'' COMMENT ''云厂商/部署形态: azure | cmcc | private | openai | anthropic | deepseek | openai_compat'' AFTER name',
    'SELECT 1'
);
PREPARE stmt_vendor FROM @sql_vendor;
EXECUTE stmt_vendor;
DEALLOCATE PREPARE stmt_vendor;

SET @col_region := (
    SELECT COUNT(*) FROM information_schema.columns
    WHERE table_schema = DATABASE() AND table_name = 'channels' AND column_name = 'region'
);
SET @sql_region := IF(
    @col_region = 0,
    'ALTER TABLE channels ADD COLUMN region VARCHAR(64) NOT NULL DEFAULT '''' COMMENT ''所属区域或私有集群标识(如 eastasia / 呼和浩特池 / 深圳A100)'' AFTER vendor',
    'SELECT 1'
);
PREPARE stmt_region FROM @sql_region;
EXECUTE stmt_region;
DEALLOCATE PREPARE stmt_region;

SET @col_api_version := (
    SELECT COUNT(*) FROM information_schema.columns
    WHERE table_schema = DATABASE() AND table_name = 'channels' AND column_name = 'api_version'
);
SET @sql_api_version := IF(
    @col_api_version = 0,
    'ALTER TABLE channels ADD COLUMN api_version VARCHAR(32) NOT NULL DEFAULT '''' COMMENT ''上游协议版本(Azure OpenAI 必填如 2024-10-21)'' AFTER region',
    'SELECT 1'
);
PREPARE stmt_api_version FROM @sql_api_version;
EXECUTE stmt_api_version;
DEALLOCATE PREPARE stmt_api_version;

-- 2. Idempotently extend model_pricings table with enterprise model catalog metadata
SET @col_display := (
    SELECT COUNT(*) FROM information_schema.columns
    WHERE table_schema = DATABASE() AND table_name = 'model_pricings' AND column_name = 'display_name'
);
SET @sql_display := IF(
    @col_display = 0,
    'ALTER TABLE model_pricings ADD COLUMN display_name VARCHAR(128) NOT NULL DEFAULT '''' COMMENT ''控制台展示名称'' AFTER model_type',
    'SELECT 1'
);
PREPARE stmt_display FROM @sql_display;
EXECUTE stmt_display;
DEALLOCATE PREPARE stmt_display;

SET @col_owner := (
    SELECT COUNT(*) FROM information_schema.columns
    WHERE table_schema = DATABASE() AND table_name = 'model_pricings' AND column_name = 'provider_owner'
);
SET @sql_owner := IF(
    @col_owner = 0,
    'ALTER TABLE model_pricings ADD COLUMN provider_owner VARCHAR(64) NOT NULL DEFAULT '''' COMMENT ''模型归属方(OpenAI/Anthropic/DeepSeek/Qwen/BAAI/Zhipu)'' AFTER display_name',
    'SELECT 1'
);
PREPARE stmt_owner FROM @sql_owner;
EXECUTE stmt_owner;
DEALLOCATE PREPARE stmt_owner;

SET @col_ctx := (
    SELECT COUNT(*) FROM information_schema.columns
    WHERE table_schema = DATABASE() AND table_name = 'model_pricings' AND column_name = 'context_window'
);
SET @sql_ctx := IF(
    @col_ctx = 0,
    'ALTER TABLE model_pricings ADD COLUMN context_window INT NOT NULL DEFAULT 0 COMMENT ''上下文窗口大小(tokens)'' AFTER provider_owner',
    'SELECT 1'
);
PREPARE stmt_ctx FROM @sql_ctx;
EXECUTE stmt_ctx;
DEALLOCATE PREPARE stmt_ctx;

SET @col_caps := (
    SELECT COUNT(*) FROM information_schema.columns
    WHERE table_schema = DATABASE() AND table_name = 'model_pricings' AND column_name = 'capabilities'
);
SET @sql_caps := IF(
    @col_caps = 0,
    'ALTER TABLE model_pricings ADD COLUMN capabilities VARCHAR(255) NOT NULL DEFAULT '''' COMMENT ''能力标签(逗号分隔, 如 chat,stream,vision,tools,reasoning)'' AFTER context_window',
    'SELECT 1'
);
PREPARE stmt_caps FROM @sql_caps;
EXECUTE stmt_caps;
DEALLOCATE PREPARE stmt_caps;

SET @col_desc := (
    SELECT COUNT(*) FROM information_schema.columns
    WHERE table_schema = DATABASE() AND table_name = 'model_pricings' AND column_name = 'description'
);
SET @sql_desc := IF(
    @col_desc = 0,
    'ALTER TABLE model_pricings ADD COLUMN description VARCHAR(512) NOT NULL DEFAULT '''' COMMENT ''模型说明与适用场景'' AFTER capabilities',
    'SELECT 1'
);
PREPARE stmt_desc FROM @sql_desc;
EXECUTE stmt_desc;
DEALLOCATE PREPARE stmt_desc;

-- 3. Backfill local mock channels vendor tags if unset
UPDATE channels
SET vendor = 'openai', region = 'local-mock'
WHERE id = 1 AND name = 'mock-openai-primary' AND vendor = 'openai_compat';

UPDATE channels
SET vendor = 'anthropic', region = 'local-mock'
WHERE id = 2 AND name = 'mock-claude-backup' AND vendor = 'openai_compat';

-- 4. Upsert enterprise model catalog metadata for existing 12 models + add multi-cloud / private-cloud seed models
INSERT INTO model_pricings (
    model, model_type, display_name, provider_owner, context_window, capabilities, description,
    input_micro_per_1k, output_micro_per_1k, cached_input_micro_1k, per_call_micro, status
) VALUES
('gpt-4o',                 'chat',      'GPT-4o',                 'OpenAI',    128000, 'chat,stream,vision,tools,json',     '通用多模态旗舰模型，适合复杂推理与跨模态理解（微软云 Azure / OpenAI 主力部署）', 1250, 5000, 625, 0, 1),
('gpt-4o-mini',            'chat',      'GPT-4o Mini',            'OpenAI',    128000, 'chat,stream,vision,tools,json',     '高性价比轻量多模态模型，适合客服、摘要与高并发分类路由',                         75,   300,  38,  0, 1),
('deepseek-chat',          'chat',      'DeepSeek Chat (V3)',     'DeepSeek',  128000, 'chat,stream,tools,json',            '中文与代码生成高性价比模型，支持移动云 MaaS 与私有化部署',                         135,  550,  35,  0, 1),
('deepseek-reasoner',      'chat',      'DeepSeek Reasoner (R1)', 'DeepSeek',  128000, 'chat,stream,reasoning',             '强推理思维链模型，支持 <think> / reasoning_content 透明流式透传',                 275,  1100, 70,  0, 1),
('claude-3-5-sonnet',      'chat',      'Claude 3.5 Sonnet',      'Anthropic', 200000, 'chat,stream,vision,tools',          '工程编码与长文本写作标杆，支持原生 /v1/messages 与 OpenAI 协议互转',              1500, 7500, 150, 0, 1),
('text-embedding-3-small', 'embedding', 'Text Embedding 3 Small', 'OpenAI',    8191,   'embedding',                         '轻量向量化模型，支持 Azure / OpenAI / 私有网关统一向量检索',                       10,   0,    10,  0, 1),
('bge-reranker-v2-m3',     'rerank',    'BGE Reranker v2 M3',     'BAAI',      8192,   'rerank',                            '多语种 RAG 精排模型，适合知识库文档二次打分重排',                                  25,   0,    25,  0, 1),
('dall-e-3',               'image',     'DALL-E 3',               'OpenAI',    0,      'image_gen',                         '高质量文本生图模型，按次固定扣费并支持微软云 Azure 镜像部署',                      0,    0,    0,   20000, 1),
('gpt-image-1',            'image',     'GPT Image 1',            'OpenAI',    0,      'image_gen',                         '新一代图像生成与指令编辑模型，按次计费',                                           0,    0,    0,   20000, 1),
('tts-1',                  'audio_tts', 'TTS-1',                  'OpenAI',    0,      'audio_tts',                         '低延迟实时语音合成（MP3/WAV），按千字符近似输入量结算',                            7500, 0,    7500, 0, 1),
('tts-1-hd',               'audio_tts', 'TTS-1 HD',               'OpenAI',    0,      'audio_tts',                         '高保真播报级语音合成模型',                                                         15000, 0,   15000, 0, 1),
('whisper-1',              'audio_stt', 'Whisper-1',              'OpenAI',    0,      'audio_stt',                         '多语种高精度语音转文字识别模型',                                                   50000, 0,   50000, 0, 1),
('qwen-max',               'chat',      '通义千问 Qwen-Max',      'Qwen',      128000, 'chat,stream,tools,json',            '中文旗舰商用大模型，移动云 / 政企专有云常用接入型号',                              1000, 3000, 500, 0, 1),
('qwen2.5-72b-instruct',   'chat',      'Qwen2.5-72B Instruct',   'Qwen',      128000, 'chat,stream,tools,json',            '开源旗舰千问模型，常通过 vLLM/SGLang 部署于企业私有 GPU 集群',                   160,  480,  80,  0, 1),
('deepseek-v3',            'chat',      'DeepSeek-V3 (标准别名)', 'DeepSeek',  128000, 'chat,stream,tools,json',            'DeepSeek-V3 标准化逻辑模型，可通过渠道 model_mapping 映射至云厂商内部 ID',        135,  550,  35,  0, 1),
('deepseek-r1',            'chat',      'DeepSeek-R1 (标准别名)', 'DeepSeek',  128000, 'chat,stream,reasoning',             'DeepSeek-R1 标准化逻辑模型，适用于微软云/移动云/私有云统一调用',                    275,  1100, 70,  0, 1),
('glm-4-plus',             'chat',      '智谱 GLM-4-Plus',        'Zhipu',     128000, 'chat,stream,tools,json',            '国内政务/运营商 MaaS 常见商用通用模型',                                            500,  500,  250, 0, 1),
('bge-m3',                 'embedding', 'BGE-M3 多语种向量',      'BAAI',      8192,   'embedding',                         '私有化 RAG 默认开源多语种密集+稀疏检索向量模型',                                   12,   0,    12,  0, 1)
ON DUPLICATE KEY UPDATE
    model_type            = VALUES(model_type),
    display_name          = IF(model_pricings.display_name = '', VALUES(display_name), model_pricings.display_name),
    provider_owner        = IF(model_pricings.provider_owner = '', VALUES(provider_owner), model_pricings.provider_owner),
    context_window        = IF(model_pricings.context_window = 0, VALUES(context_window), model_pricings.context_window),
    capabilities          = IF(model_pricings.capabilities = '', VALUES(capabilities), model_pricings.capabilities),
    description           = IF(model_pricings.description = '', VALUES(description), model_pricings.description);
