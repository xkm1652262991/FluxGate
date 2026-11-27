SET NAMES utf8mb4;

-- Stage 6A: Dynamic model pricing catalog
CREATE TABLE IF NOT EXISTS model_pricings (
    id                    BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    model                 VARCHAR(128)    NOT NULL COMMENT '模型标识(小写匹配)',
    model_type            VARCHAR(32)     NOT NULL DEFAULT 'chat' COMMENT 'chat | embedding | rerank',
    input_micro_per_1k    BIGINT          NOT NULL DEFAULT 500 COMMENT '每1K输入Token消耗micro_quota',
    output_micro_per_1k   BIGINT          NOT NULL DEFAULT 1500 COMMENT '每1K输出Token消耗micro_quota',
    cached_input_micro_1k BIGINT          NOT NULL DEFAULT 250 COMMENT '命中Prompt Cache每1K输入Token消耗micro_quota',
    per_call_micro        BIGINT          NOT NULL DEFAULT 0 COMMENT '按次固定附加费(micro_quota)',
    status                TINYINT         NOT NULL DEFAULT 1 COMMENT '1:启用 2:禁用',
    updated_at            DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    UNIQUE KEY uk_model (model),
    KEY idx_model_type_status (model_type, status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

INSERT IGNORE INTO model_pricings (model, model_type, input_micro_per_1k, output_micro_per_1k, cached_input_micro_1k, per_call_micro, status) VALUES
('gpt-4o',                 'chat',      1250, 5000, 625, 0, 1),
('gpt-4o-mini',            'chat',      75,   300,  38,  0, 1),
('deepseek-chat',          'chat',      135,  550,  35,  0, 1),
('deepseek-reasoner',      'chat',      275,  1100, 70,  0, 1),
('claude-3-5-sonnet',      'chat',      1500, 7500, 150, 0, 1),
('text-embedding-3-small', 'embedding', 10,   0,    10,  0, 1),
('bge-reranker-v2-m3',     'rerank',    25,   0,    25,  0, 1);
