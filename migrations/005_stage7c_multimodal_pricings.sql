SET NAMES utf8mb4;

-- Stage 7C: 扩展模型动态定价字典表注释并初始化多模态计费种子（文生图 / TTS 语音合成 / STT 语音识别）
ALTER TABLE model_pricings
    MODIFY COLUMN model_type VARCHAR(32) NOT NULL DEFAULT 'chat' COMMENT 'chat | embedding | rerank | image | audio_tts | audio_stt';

INSERT INTO model_pricings (model, model_type, input_micro_per_1k, output_micro_per_1k, cached_input_micro_1k, per_call_micro, status) VALUES
('dall-e-3',    'image',     0,     0, 0,     20000, 1),
('gpt-image-1', 'image',     0,     0, 0,     20000, 1),
('tts-1',       'audio_tts', 7500,  0, 7500,  0,     1),
('tts-1-hd',    'audio_tts', 15000, 0, 15000, 0,     1),
('whisper-1',   'audio_stt', 50000, 0, 50000, 0,     1)
ON DUPLICATE KEY UPDATE
    model_type            = VALUES(model_type),
    input_micro_per_1k    = VALUES(input_micro_per_1k),
    output_micro_per_1k   = VALUES(output_micro_per_1k),
    cached_input_micro_1k = VALUES(cached_input_micro_1k),
    per_call_micro        = VALUES(per_call_micro);

-- 若本地 mock-openai-primary 演示渠道存在，为其追加 Stage 7C 多模态演示模型并同步 channel_abilities 倒排索引
UPDATE channels
SET models = JSON_ARRAY(
    'gpt-4o',
    'gpt-4o-mini',
    'deepseek-chat',
    'deepseek-reasoner',
    'text-embedding-3-small',
    'bge-reranker-v2-m3',
    'dall-e-3',
    'gpt-image-1',
    'tts-1',
    'tts-1-hd',
    'whisper-1'
)
WHERE id = 1
  AND name = 'mock-openai-primary'
  AND base_url = 'http://127.0.0.1:19090';

INSERT IGNORE INTO channel_abilities (tier_group, model, channel_id, enabled, priority, weight)
SELECT grp, mdl, ch.id, 1, ch.priority, ch.weight
FROM channels ch
JOIN (
    SELECT 'default' AS grp UNION ALL
    SELECT 'vip' UNION ALL
    SELECT 'enterprise'
) t ON 1 = 1
JOIN (
    SELECT 'dall-e-3' AS mdl UNION ALL
    SELECT 'gpt-image-1' UNION ALL
    SELECT 'tts-1' UNION ALL
    SELECT 'tts-1-hd' UNION ALL
    SELECT 'whisper-1'
) m ON 1 = 1
WHERE ch.id = 1
  AND ch.name = 'mock-openai-primary'
  AND ch.base_url = 'http://127.0.0.1:19090'
  AND ch.status = 1;
