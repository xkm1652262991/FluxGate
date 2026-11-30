export interface HealthStatus {
  status: string;
  service: string;
  version: string;
  mode: string;
  role: string;
  kafka_enabled?: boolean;
  request_id?: string;
}

export interface Tenant {
  id: number;
  name: string;
  tier_group: string;
  status: number;
  total_quota: number;
  used_quota: number;
  rpm_limit: number;
  tpm_limit: number;
  max_inflight: number;
  budget_period: "none" | "daily" | "monthly" | string;
  budget_limit_quota: number;
  budget_used_quota: number;
  budget_period_key?: string;
  created_at: string;
  updated_at: string;
  runtime_available?: number;
  runtime_frozen?: number;
  runtime_budget_used?: number;
  runtime_budget_frozen?: number;
  budget_reset_at?: string | null;
}

export interface APIKey {
  id: number;
  tenant_id: number;
  name: string;
  key_prefix: string;
  status: number;
  quota_limit: number;
  used_quota: number;
  allowed_models?: string[];
  rpm_limit: number;
  tpm_limit: number;
  max_inflight: number;
  budget_period: "none" | "daily" | "monthly" | string;
  budget_limit_quota: number;
  budget_used_quota: number;
  budget_period_key?: string;
  expires_at?: string | null;
  created_at: string;
  updated_at: string;
  runtime_budget_used?: number;
  runtime_budget_frozen?: number;
  budget_reset_at?: string | null;
}

export interface CreateAPIKeyResponse {
  raw_key: string;
  api_key: APIKey;
}

export interface Channel {
  id: number;
  name: string;
  provider_type: "openai" | "anthropic" | "mock" | string;
  base_url: string;
  models: string[];
  model_mapping?: Record<string, string>;
  tier_groups: string[];
  priority: number;
  weight: number;
  status: number; // 1 enabled, 2 disabled, 3 hard_tripped
  trip_reason?: string;
  created_at: string;
  updated_at: string;
}

export interface ChannelRuntimeStat {
  channel_id: number;
  name: string;
  provider_type: string;
  priority: number;
  weight: number;
  status: number;
  inflight: number;
  ewma_ttft_ms: number;
  ewma_tpot_ms: number;
  cost_score: number;
  breaker_state: "closed" | "cooling_429" | "open" | "half_open" | "hard_tripped" | "disabled" | string;
  cooldown_remaining_ms: number;
  window_requests: number;
  window_failures: number;
  trip_reason?: string;
  cluster_synced?: boolean;
}

export interface AttemptTrace {
  attempt: number;
  channel_id: number;
  provider: string;
  model: string;
  status_code: number;
  latency_ms: number;
  error?: string;
}

export interface UsageLog {
  id: number;
  request_id: string;
  tenant_id: number;
  api_key_id: number;
  endpoint?: string;
  channel_id: number;
  provider_type: string;
  requested_model: string;
  actual_model: string;
  is_stream: boolean;
  status_code: number;
  prompt_tokens: number;
  completion_tokens: number;
  reserved_quota: number;
  cost_quota: number;
  ttft_ms: number;
  total_latency_ms: number;
  retry_count: number;
  finish_status: string;
  error_code: string;
  error_detail?: string;
  request_summary?: string;
  response_summary?: string;
  attempts?: AttemptTrace[];
  created_at: string;
}

export interface AlertRule {
  id: number;
  name: string;
  rule_type: "breaker_open" | "error_rate" | "budget_threshold" | string;
  threshold_value: number;
  cooldown_sec: number;
  webhook_type: "feishu" | "dingtalk" | "wecom" | "generic" | string;
  webhook_url: string;
  enabled: boolean;
  created_at: string;
  updated_at: string;
}

export interface AlertEvent {
  id: number;
  rule_id: number;
  rule_name: string;
  rule_type: string;
  severity: "info" | "warning" | "critical" | string;
  dedup_key?: string;
  title: string;
  message: string;
  webhook_status: "skipped" | "sent" | "failed" | string;
  webhook_error?: string;
  created_at: string;
}

export interface QuotaLedgerEntry {
  id: number;
  request_id: string;
  tenant_id: number;
  api_key_id: number;
  event_type: number; // 1 consume, 2 grant, 3 reconcile
  delta_quota: number;
  prompt_tokens: number;
  completion_tokens: number;
  created_at: string;
}

export interface TimeSeriesPoint {
  bucket: string;
  requests: number;
  tokens: number;
  avg_ttft_ms: number;
  p95_ttft_ms: number;
}

export interface ChannelShare {
  channel_id: number;
  provider_type: string;
  requests: number;
  tokens: number;
}

export interface MetricsOverview {
  total_requests: number;
  success_requests: number;
  total_prompt_tokens: number;
  total_completion_tokens: number;
  total_cost_quota: number;
  avg_ttft_ms: number;
  p50_ttft_ms: number;
  p95_ttft_ms: number;
  p99_ttft_ms: number;
  timeseries: TimeSeriesPoint[];
  channel_distribution: ChannelShare[];
}

export interface ToolCall {
  index?: number;
  id?: string;
  type?: string;
  function: {
    name?: string;
    arguments?: string;
  };
}

export interface ChatMessage {
  role: "system" | "user" | "assistant" | "tool";
  content: string;
  reasoning_content?: string;
  tool_calls?: ToolCall[];
}

export interface ModelPricing {
  id: number;
  model: string;
  model_type: "chat" | "embedding" | "rerank" | "image" | "audio_tts" | "audio_stt" | string;
  input_micro_per_1k: number;
  output_micro_per_1k: number;
  cached_input_micro_1k: number;
  per_call_micro: number;
  status: number;
  updated_at: string;
}

export interface ImageGenerationResponse {
  created: number;
  data: Array<{ url?: string; b64_json?: string; revised_prompt?: string }>;
}

export interface AudioTranscriptionResponse {
  text: string;
  language?: string;
  duration?: number;
}

export interface EmbeddingResponse {
  object: string;
  data: Array<{ object: string; index: number; embedding: number[] | string }>;
  model: string;
  usage?: { prompt_tokens: number; total_tokens: number };
}

export interface RerankResponse {
  id?: string;
  model: string;
  results: Array<{ index: number; relevance_score: number; document?: unknown }>;
  usage?: { prompt_tokens: number; total_tokens: number };
}

export interface StreamTelemetry {
  phase: "idle" | "reserving" | "streaming" | "settled" | "aborted" | "error";
  requestId: string;
  channelId: number;
  provider: string;
  retryCount: number;
  ttftMs: number;
  tpotMs: number;
  totalElapsedMs: number;
  promptTokens: number;
  completionTokens: number;
  totalTokens: number;
  reservedQuota: number;
  settledQuota: number;
  refundedQuota: number;
  errorMessage?: string;
}
