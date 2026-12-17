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
  can_reveal?: boolean;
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

export interface RevealChannelKeyResponse {
  channel_id: number;
  channel_name: string;
  api_key: string;
  masked_key: string;
}

export interface RevealAPIKeyResponse {
  api_key_id: number;
  name: string;
  key_prefix: string;
  raw_key: string;
  masked_key: string;
}

export interface Channel {
  id: number;
  credential_id?: number;
  credential_name?: string;
  name: string;
  vendor?: string;
  region?: string;
  api_version?: string;
  provider_type: "openai" | "azure_openai" | "anthropic" | "mock" | string;
  base_url: string;
  extra_headers?: Record<string, string>;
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
  vendor?: string;
  region?: string;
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
  display_name?: string;
  provider_owner?: string;
  context_window?: number;
  capabilities?: string[];
  description?: string;
  input_micro_per_1k: number;
  output_micro_per_1k: number;
  cached_input_micro_1k: number;
  per_call_micro: number;
  status: number;
  updated_at: string;
}

export interface ChannelTestResult {
  channel_id: number;
  channel_name: string;
  vendor: string;
  provider_type: string;
  success: boolean;
  status_code: number;
  latency_ms: number;
  probe_target: string;
  message: string;
  tested_model?: string;
  models_found?: string[];
}

export interface ChannelModelsDiscoverResult {
  channel_id: number;
  channel_name: string;
  credential_id?: number;
  credential_name?: string;
  vendor: string;
  provider_type: string;
  base_url: string;
  probe_target?: string;
  models: string[];
  existing_models?: string[];
  added_models?: string[];
  removed_models?: string[];
  unpriced_models?: string[];
  synced_models?: string[];
  sync_mode?: "merge" | "replace" | string;
  applied: boolean;
  warning?: string;
  message: string;
}

export interface PreviewChannelModelsPayload {
  channel_id?: number;
  credential_id?: number;
  vendor?: string;
  provider_type?: string;
  base_url?: string;
  api_version?: string;
  api_key?: string;
  extra_headers?: Record<string, string>;
  current_models?: string[];
  model_mapping?: Record<string, string>;
}

export interface FetchChannelModelsOptions {
  apply?: boolean;
  mode?: "merge" | "replace";
  selected_models?: string[];
  model_mapping_additions?: Record<string, string>;
  auto_create_pricings?: boolean;
}

export interface EnsureDefaultPricingsResponse {
  created: ModelPricing[];
  created_count: number;
  message: string;
}

export interface ModelCatalogBinding {
  channel_id: number;
  channel_name: string;
  vendor: string;
  region?: string;
  provider_type: string;
  upstream_model: string;
  mapped: boolean;
  priority: number;
  weight: number;
  channel_status: number;
  breaker_state: string;
  ewma_ttft_ms: number;
  tier_groups?: string[];
}

export interface ModelCatalogItem extends ModelPricing {
  channel_count: number;
  healthy_count: number;
  unbound: boolean;
  bindings: ModelCatalogBinding[];
}

export interface ModelCatalogResponse {
  items: ModelCatalogItem[];
  summary: {
    total_models: number;
    bound_models: number;
    unbound_models: number;
    healthy_models: number;
    total_channels: number;
  };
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

export interface ProviderCredential {
  id: number;
  name: string;
  vendor: string;
  provider_type: "openai" | "azure_openai" | "anthropic" | "mock" | string;
  region?: string;
  base_url: string;
  api_version?: string;
  key_masked: string;
  extra_headers?: Record<string, string>;
  status: number;
  remark?: string;
  channel_count: number;
  model_count: number;
  bound_models?: string[];
  created_at: string;
  updated_at: string;
}

export interface RevealCredentialResponse {
  credential_id: number;
  name: string;
  api_key: string;
  masked_key: string;
}

export interface RegisterModelPayload {
  model: string;
  model_type: string;
  display_name?: string;
  provider_owner?: string;
  context_window?: number;
  capabilities?: string[];
  description?: string;
  input_micro_per_1k: number;
  output_micro_per_1k: number;
  cached_input_micro_1k: number;
  per_call_micro: number;
  status?: number;
  binding_mode?: "none" | "credential" | "new_credential" | "existing_channel" | string;
  credential_id?: number;
  channel_id?: number;
  channel_name?: string;
  upstream_model?: string;
  tier_groups?: string[];
  priority?: number;
  weight?: number;
  credential_name?: string;
  vendor?: string;
  provider_type?: string;
  region?: string;
  base_url?: string;
  api_version?: string;
  api_key?: string;
  extra_headers?: Record<string, string>;
}

export interface RegisterModelResponse {
  pricing: ModelPricing;
  credential?: ProviderCredential | null;
  channel?: Channel | null;
  message: string;
}

export interface APIKeyAccessCheckResult {
  api_key_id: number;
  name: string;
  tenant_id: number;
  tier_group: string;
  active: boolean;
  expired: boolean;
  expires_at?: string;
  allowed_models?: string[];
  accessible_models: string[];
  blocked_models: string[];
  message: string;
}
