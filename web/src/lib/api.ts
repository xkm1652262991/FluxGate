import type {
  APIKey,
  APIKeyAccessCheckResult,
  AlertEvent,
  AlertRule,
  AudioTranscriptionResponse,
  Channel,
  ChannelModelsDiscoverResult,
  ChannelRuntimeStat,
  ChannelTestResult,
  ChatMessage,
  CreateAPIKeyResponse,
  EmbeddingResponse,
  EnsureDefaultPricingsResponse,
  FetchChannelModelsOptions,
  HealthStatus,
  ImageGenerationResponse,
  MetricsOverview,
  ModelCatalogResponse,
  ModelPricing,
  PreviewChannelModelsPayload,
  ProviderCredential,
  QuotaLedgerEntry,
  RegisterModelPayload,
  RegisterModelResponse,
  RerankResponse,
  RevealAPIKeyResponse,
  RevealChannelKeyResponse,
  RevealCredentialResponse,
  StreamTelemetry,
  Tenant,
  ToolCall,
  UsageLog,
} from "./types";

const rawApiBase = process.env.NEXT_PUBLIC_API_BASE;
const API_BASE = (
  rawApiBase !== undefined
    ? rawApiBase
    : typeof window !== "undefined" &&
        window.location.hostname !== "localhost" &&
        window.location.hostname !== "127.0.0.1"
      ? ""
      : "http://127.0.0.1:8080"
).replace(/\/+$/, "");

const ADMIN_TOKEN_KEY = "fluxgate_admin_token";
const PLAYGROUND_KEY_STORAGE = "fluxgate_playground_api_key";

export function getAdminToken(): string | null {
  if (typeof window === "undefined") return null;
  return window.localStorage.getItem(ADMIN_TOKEN_KEY);
}

export function setAdminToken(token: string): void {
  if (typeof window === "undefined") return;
  window.localStorage.setItem(ADMIN_TOKEN_KEY, token);
}

export function clearAdminToken(): void {
  if (typeof window === "undefined") return;
  window.localStorage.removeItem(ADMIN_TOKEN_KEY);
}

export function getSavedPlaygroundKey(): string {
  if (typeof window === "undefined") return "";
  return window.localStorage.getItem(PLAYGROUND_KEY_STORAGE) || "";
}

export function setSavedPlaygroundKey(rawKey: string): void {
  if (typeof window === "undefined") return;
  window.localStorage.setItem(PLAYGROUND_KEY_STORAGE, rawKey);
}

export class ApiError extends Error {
  status: number;
  code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

async function adminFetch<T>(path: string, init: RequestInit = {}): Promise<T> {
  const token = getAdminToken();
  const headers = new Headers(init.headers || {});
  if (!headers.has("Content-Type") && init.body) {
    headers.set("Content-Type", "application/json");
  }
  if (token) {
    headers.set("Authorization", `Bearer ${token}`);
  }

  const resp = await fetch(`${API_BASE}${path}`, {
    ...init,
    headers,
    cache: "no-store",
  });

  if (resp.status === 401 && !path.startsWith("/api/admin/auth/")) {
    clearAdminToken();
    if (typeof window !== "undefined") {
      window.location.href = "/login";
    }
    throw new ApiError(401, "unauthorized", "登录态已过期，请重新登录");
  }

  const text = await resp.text();
  let parsed: unknown = {};
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      parsed = { message: text };
    }
  }

  if (!resp.ok) {
    const errObj = (parsed as { error?: { code?: string; message?: string }; message?: string })?.error;
    throw new ApiError(
      resp.status,
      errObj?.code || "api_error",
      errObj?.message || (parsed as { message?: string })?.message || `HTTP ${resp.status}`,
    );
  }
  return parsed as T;
}

export async function fetchHealth(): Promise<HealthStatus> {
  const resp = await fetch(`${API_BASE}/healthz`, { cache: "no-store" });
  if (!resp.ok) throw new Error(`健康检查失败：${resp.status}`);
  return (await resp.json()) as HealthStatus;
}

export async function fetchKeyModels(apiKey: string, signal?: AbortSignal): Promise<string[]> {
  const trimmed = apiKey.trim();
  if (!trimmed) return [];
  const resp = await fetch(`${API_BASE}/v1/models`, {
    method: "GET",
    headers: {
      Authorization: `Bearer ${trimmed}`,
    },
    cache: "no-store",
    signal,
  });
  const text = await resp.text();
  let parsed: { data?: Array<{ id?: string }>; error?: { message?: string }; message?: string } = {};
  if (text) {
    try {
      parsed = JSON.parse(text) as typeof parsed;
    } catch {
      parsed = { message: text };
    }
  }
  if (!resp.ok) {
    throw new Error(parsed.error?.message || parsed.message || `HTTP ${resp.status}`);
  }
  const ids = (parsed.data || [])
    .map((m) => (m.id || "").trim())
    .filter(Boolean);
  return Array.from(new Set(ids));
}

export async function loginAdmin(username: string, password: string): Promise<{ token: string; expires_at: string; username: string }> {
  const res = await adminFetch<{ token: string; expires_at: string; username: string }>("/api/admin/auth/login", {
    method: "POST",
    body: JSON.stringify({ username, password }),
  });
  setAdminToken(res.token);
  return res;
}

export async function listTenants(): Promise<Tenant[]> {
  const res = await adminFetch<{ items: Tenant[] }>("/api/admin/tenants");
  return res.items || [];
}

export async function createTenant(payload: {
  name: string;
  tier_group: string;
  total_quota: number;
  rpm_limit: number;
  tpm_limit: number;
  max_inflight: number;
  budget_period?: string;
  budget_limit_quota?: number;
}): Promise<Tenant> {
  return adminFetch<Tenant>("/api/admin/tenants", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export async function updateTenant(
  id: number,
  payload: Partial<
    Pick<
      Tenant,
      "name" | "tier_group" | "status" | "rpm_limit" | "tpm_limit" | "max_inflight" | "budget_period" | "budget_limit_quota"
    >
  >,
): Promise<Tenant> {
  return adminFetch<Tenant>(`/api/admin/tenants/${id}`, {
    method: "PATCH",
    body: JSON.stringify(payload),
  });
}

export async function grantTenantQuota(id: number, deltaQuota: number): Promise<Tenant> {
  return adminFetch<Tenant>(`/api/admin/tenants/${id}/grant`, {
    method: "POST",
    body: JSON.stringify({ delta_quota: deltaQuota }),
  });
}

export async function listAPIKeys(tenantId?: number): Promise<APIKey[]> {
  const qs = tenantId ? `?tenant_id=${tenantId}` : "";
  const res = await adminFetch<{ items: APIKey[] }>(`/api/admin/api-keys${qs}`);
  return res.items || [];
}

export async function createAPIKey(payload: {
  tenant_id: number;
  name: string;
  quota_limit?: number;
  allowed_models?: string[];
  expires_at?: string;
  rpm_limit?: number;
  tpm_limit?: number;
  max_inflight?: number;
  budget_period?: string;
  budget_limit_quota?: number;
}): Promise<CreateAPIKeyResponse> {
  return adminFetch<CreateAPIKeyResponse>("/api/admin/api-keys", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export async function updateAPIKey(
  id: number,
  payload: Partial<
    Pick<
      APIKey,
      "name" | "status" | "quota_limit" | "rpm_limit" | "tpm_limit" | "max_inflight" | "budget_period" | "budget_limit_quota"
    >
  > & {
    allowed_models?: string[];
    expires_at?: string | null;
    clear_expires_at?: boolean;
  },
): Promise<APIKey> {
  return adminFetch<APIKey>(`/api/admin/api-keys/${id}`, {
    method: "PATCH",
    body: JSON.stringify(payload),
  });
}

export async function deleteAPIKey(id: number): Promise<void> {
  await adminFetch(`/api/admin/api-keys/${id}`, { method: "DELETE" });
}

export async function revealAPIKey(id: number): Promise<RevealAPIKeyResponse> {
  return adminFetch<RevealAPIKeyResponse>(`/api/admin/api-keys/${id}/reveal`, { method: "POST" });
}

export async function rotateAPIKey(id: number): Promise<CreateAPIKeyResponse> {
  return adminFetch<CreateAPIKeyResponse>(`/api/admin/api-keys/${id}/rotate`, { method: "POST" });
}

export async function testAPIKeyAccess(id: number): Promise<APIKeyAccessCheckResult> {
  return adminFetch<APIKeyAccessCheckResult>(`/api/admin/api-keys/${id}/test-access`, { method: "POST" });
}

export async function listChannels(): Promise<Channel[]> {
  const res = await adminFetch<{ items: Channel[] }>("/api/admin/channels");
  return res.items || [];
}

export async function listChannelRuntimeStats(): Promise<ChannelRuntimeStat[]> {
  const res = await adminFetch<{ items: ChannelRuntimeStat[] }>("/api/admin/channels/runtime-stats");
  return res.items || [];
}

export async function createChannel(payload: {
  credential_id?: number;
  name: string;
  vendor?: string;
  region?: string;
  api_version?: string;
  provider_type: string;
  base_url: string;
  api_key: string;
  extra_headers?: Record<string, string>;
  models: string[];
  model_mapping?: Record<string, string>;
  tier_groups: string[];
  priority: number;
  weight: number;
  status?: number;
}): Promise<Channel> {
  return adminFetch<Channel>("/api/admin/channels", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export async function updateChannel(
  id: number,
  payload: {
    credential_id?: number;
    name?: string;
    vendor?: string;
    region?: string;
    api_version?: string;
    provider_type?: string;
    base_url?: string;
    api_key?: string;
    extra_headers?: Record<string, string>;
    models?: string[];
    model_mapping?: Record<string, string>;
    tier_groups?: string[];
    priority?: number;
    weight?: number;
    status?: number;
  },
): Promise<Channel> {
  return adminFetch<Channel>(`/api/admin/channels/${id}`, {
    method: "PATCH",
    body: JSON.stringify(payload),
  });
}

export async function deleteChannel(id: number): Promise<void> {
  await adminFetch(`/api/admin/channels/${id}`, { method: "DELETE" });
}

export async function resetChannelBreaker(id: number): Promise<Channel> {
  return adminFetch<Channel>(`/api/admin/channels/${id}/reset-breaker`, { method: "POST" });
}

export async function testChannel(id: number, model?: string): Promise<ChannelTestResult> {
  return adminFetch<ChannelTestResult>(`/api/admin/channels/${id}/test`, {
    method: "POST",
    body: JSON.stringify(model ? { model } : {}),
  });
}

export async function previewChannelModels(
  payload: PreviewChannelModelsPayload,
): Promise<ChannelModelsDiscoverResult> {
  return adminFetch<ChannelModelsDiscoverResult>("/api/admin/channels/fetch-models-preview", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export async function fetchChannelModels(
  id: number,
  options: boolean | FetchChannelModelsOptions = false,
): Promise<ChannelModelsDiscoverResult> {
  const body: FetchChannelModelsOptions = typeof options === "boolean" ? { apply: options } : options;
  return adminFetch<ChannelModelsDiscoverResult>(`/api/admin/channels/${id}/fetch-models`, {
    method: "POST",
    body: JSON.stringify(body),
  });
}

export async function ensureDefaultPricings(models: string[]): Promise<EnsureDefaultPricingsResponse> {
  return adminFetch<EnsureDefaultPricingsResponse>("/api/admin/pricings/ensure-defaults", {
    method: "POST",
    body: JSON.stringify({ models }),
  });
}

export async function revealChannelKey(id: number): Promise<RevealChannelKeyResponse> {
  return adminFetch<RevealChannelKeyResponse>(`/api/admin/channels/${id}/reveal-key`, { method: "POST" });
}

export async function fetchMetricsOverview(hours = 24): Promise<MetricsOverview> {
  return adminFetch<MetricsOverview>(`/api/admin/metrics/overview?hours=${hours}`);
}

export async function listUsageLogs(
  params: {
    tenantId?: number;
    channelId?: number;
    requestId?: string;
    model?: string;
    statusClass?: string;
    limit?: number;
  } = {},
): Promise<UsageLog[]> {
  const q = new URLSearchParams();
  if (params.tenantId) q.set("tenant_id", String(params.tenantId));
  if (params.channelId) q.set("channel_id", String(params.channelId));
  if (params.requestId?.trim()) q.set("request_id", params.requestId.trim());
  if (params.model?.trim()) q.set("model", params.model.trim());
  if (params.statusClass?.trim()) q.set("status_class", params.statusClass.trim());
  if (params.limit) q.set("limit", String(params.limit));
  const qs = q.toString();
  const res = await adminFetch<{ items: UsageLog[] }>(`/api/admin/logs${qs ? `?${qs}` : ""}`);
  return res.items || [];
}

export async function getUsageLog(requestId: string): Promise<UsageLog> {
  return adminFetch<UsageLog>(`/api/admin/logs/${encodeURIComponent(requestId)}`);
}

export async function listAlertRules(): Promise<AlertRule[]> {
  const res = await adminFetch<{ items: AlertRule[] }>("/api/admin/alerts/rules");
  return res.items || [];
}

export async function saveAlertRule(payload: {
  id?: number;
  name: string;
  rule_type: string;
  threshold_value: number;
  cooldown_sec: number;
  webhook_type: string;
  webhook_url: string;
  enabled: boolean;
}): Promise<AlertRule> {
  return adminFetch<AlertRule>("/api/admin/alerts/rules", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export async function deleteAlertRule(id: number): Promise<void> {
  await adminFetch(`/api/admin/alerts/rules/${id}`, { method: "DELETE" });
}

export async function testAlertRule(id: number): Promise<AlertEvent> {
  return adminFetch<AlertEvent>(`/api/admin/alerts/rules/${id}/test`, { method: "POST" });
}

export async function evaluateAlertsNow(): Promise<{ emitted: AlertEvent[]; count: number }> {
  return adminFetch<{ emitted: AlertEvent[]; count: number }>("/api/admin/alerts/evaluate", {
    method: "POST",
  });
}

export async function listAlertEvents(limit = 100): Promise<AlertEvent[]> {
  const res = await adminFetch<{ items: AlertEvent[] }>(`/api/admin/alerts/events?limit=${limit}`);
  return res.items || [];
}

export async function fetchRawPrometheusMetrics(): Promise<string> {
  const token = getAdminToken();
  const headers = new Headers();
  if (token) {
    headers.set("Authorization", `Bearer ${token}`);
  }
  const resp = await fetch(`${API_BASE}/api/admin/metrics/prometheus`, {
    headers,
    cache: "no-store",
  });
  if (resp.status === 401) {
    clearAdminToken();
    throw new ApiError(401, "unauthorized", "管理员会话已过期，请重新登录");
  }
  if (!resp.ok) throw new Error(`拉取 Prometheus 指标失败：HTTP ${resp.status}`);
  return resp.text();
}

export async function listLedgerEntries(tenantId?: number, limit = 50): Promise<QuotaLedgerEntry[]> {
  const q = new URLSearchParams({ limit: String(limit) });
  if (tenantId) q.set("tenant_id", String(tenantId));
  const res = await adminFetch<{ items: QuotaLedgerEntry[] }>(`/api/admin/ledger?${q.toString()}`);
  return res.items || [];
}

export async function listModelsCatalog(filters?: {
  q?: string;
  model_type?: string;
  vendor?: string;
  bound?: string;
}): Promise<ModelCatalogResponse> {
  const params = new URLSearchParams();
  if (filters?.q?.trim()) params.set("q", filters.q.trim());
  if (filters?.model_type?.trim()) params.set("model_type", filters.model_type.trim());
  if (filters?.vendor?.trim()) params.set("vendor", filters.vendor.trim());
  if (filters?.bound?.trim()) params.set("bound", filters.bound.trim());
  const qs = params.toString();
  return adminFetch<ModelCatalogResponse>(`/api/admin/models${qs ? `?${qs}` : ""}`);
}

export async function listModelPricings(): Promise<ModelPricing[]> {
  const res = await adminFetch<{ items: ModelPricing[] }>("/api/admin/pricings");
  return res.items || [];
}

export async function upsertModelPricing(payload: {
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
}): Promise<ModelPricing> {
  return adminFetch<ModelPricing>("/api/admin/pricings", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export async function deleteModelPricing(id: number): Promise<void> {
  await adminFetch(`/api/admin/pricings/${id}`, { method: "DELETE" });
}

export async function registerModel(payload: RegisterModelPayload): Promise<RegisterModelResponse> {
  return adminFetch<RegisterModelResponse>("/api/admin/models/register", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export async function listCredentials(): Promise<ProviderCredential[]> {
  const res = await adminFetch<{ items: ProviderCredential[] }>("/api/admin/credentials");
  return res.items || [];
}

export async function createCredential(payload: {
  name: string;
  vendor?: string;
  provider_type: string;
  region?: string;
  base_url: string;
  api_version?: string;
  api_key: string;
  extra_headers?: Record<string, string>;
  status?: number;
  remark?: string;
}): Promise<ProviderCredential> {
  return adminFetch<ProviderCredential>("/api/admin/credentials", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export async function updateCredential(
  id: number,
  payload: {
    name?: string;
    vendor?: string;
    provider_type?: string;
    region?: string;
    base_url?: string;
    api_version?: string;
    api_key?: string;
    extra_headers?: Record<string, string>;
    status?: number;
    remark?: string;
  },
): Promise<ProviderCredential> {
  return adminFetch<ProviderCredential>(`/api/admin/credentials/${id}`, {
    method: "PATCH",
    body: JSON.stringify(payload),
  });
}

export async function deleteCredential(id: number): Promise<void> {
  await adminFetch(`/api/admin/credentials/${id}`, { method: "DELETE" });
}

export async function revealCredential(id: number): Promise<RevealCredentialResponse> {
  return adminFetch<RevealCredentialResponse>(`/api/admin/credentials/${id}/reveal`, { method: "POST" });
}

export async function testCredential(id: number, model?: string): Promise<ChannelTestResult> {
  return adminFetch<ChannelTestResult>(`/api/admin/credentials/${id}/test`, {
    method: "POST",
    body: JSON.stringify(model ? { model } : {}),
  });
}

export async function fetchCredentialModels(id: number): Promise<ChannelModelsDiscoverResult> {
  return adminFetch<ChannelModelsDiscoverResult>(`/api/admin/credentials/${id}/fetch-models`, {
    method: "POST",
    body: JSON.stringify({}),
  });
}

export function calculateEstimatedQuota(
  model: string,
  tierGroup: string,
  promptTokens: number,
  completionTokens: number,
): number {
  if (promptTokens <= 0 && completionTokens <= 0) return 0;
  const m = model.toLowerCase();
  let modelMult = 1.0;
  if (m.includes("claude-3-5-sonnet") || m.includes("claude-3-7-sonnet")) modelMult = 3.0;
  else if (m.includes("gpt-4o-mini") || m.includes("deepseek") || m.includes("flash")) modelMult = 0.5;
  else if (m.includes("gpt-4o") || m.includes("gpt-4")) modelMult = 2.5;

  let groupMult = 1.0;
  const g = tierGroup.toLowerCase();
  if (g === "enterprise") groupMult = 0.8;
  else if (g === "vip") groupMult = 0.9;

  const raw = ((promptTokens * 500) / 1000 + (completionTokens * 1500) / 1000) * modelMult * groupMult;
  return Math.max(1, Math.ceil(raw));
}

export async function streamChatCompletion(params: {
  apiKey: string;
  model: string;
  messages: ChatMessage[];
  stream: boolean;
  maxTokens?: number;
  tools?: unknown[];
  mockHeaders?: Record<string, string>;
  signal?: AbortSignal;
  onDelta: (deltaText: string) => void;
  onReasoningDelta?: (reasoningText: string) => void;
  onToolCalls?: (toolCalls: ToolCall[]) => void;
  onTelemetry: (telemetry: StreamTelemetry) => void;
}): Promise<StreamTelemetry> {
  const startedAt = performance.now();
  const telemetry: StreamTelemetry = {
    phase: "reserving",
    requestId: "",
    channelId: 0,
    provider: "",
    retryCount: 0,
    ttftMs: 0,
    tpotMs: 0,
    totalElapsedMs: 0,
    promptTokens: 0,
    completionTokens: 0,
    totalTokens: 0,
    reservedQuota: 0,
    settledQuota: 0,
    refundedQuota: 0,
  };
  params.onTelemetry({ ...telemetry });

  const headers: Record<string, string> = {
    "Content-Type": "application/json",
    Authorization: `Bearer ${params.apiKey.trim()}`,
    ...(params.mockHeaders || {}),
  };

  const body: Record<string, unknown> = {
    model: params.model,
    messages: params.messages.map((m) => ({
      role: m.role,
      content: m.content,
      ...(m.tool_calls && m.tool_calls.length > 0 ? { tool_calls: m.tool_calls } : {}),
    })),
    stream: params.stream,
  };
  if (params.stream) {
    body.stream_options = { include_usage: true };
  }
  if (params.maxTokens && params.maxTokens > 0) {
    body.max_tokens = params.maxTokens;
  }
  if (params.tools && params.tools.length > 0) {
    body.tools = params.tools;
  }

  const resp = await fetch(`${API_BASE}/v1/chat/completions`, {
    method: "POST",
    headers,
    body: JSON.stringify(body),
    signal: params.signal,
  });

  telemetry.requestId = resp.headers.get("X-FluxGate-Request-Id") || "";
  telemetry.channelId = Number(resp.headers.get("X-FluxGate-Channel-Id") || 0);
  telemetry.provider = resp.headers.get("X-FluxGate-Provider") || "";
  telemetry.retryCount = Number(resp.headers.get("X-FluxGate-Retry-Count") || 0);
  telemetry.ttftMs = Number(resp.headers.get("X-FluxGate-TTFT-Ms") || 0);
  telemetry.reservedQuota = Number(resp.headers.get("X-FluxGate-Reserved-Quota") || 0);

  if (!resp.ok) {
    const errText = await resp.text();
    let msg = `HTTP ${resp.status}`;
    try {
      const parsed = JSON.parse(errText) as { error?: { message?: string } };
      msg = parsed.error?.message || msg;
    } catch {
      if (errText) msg = errText;
    }
    telemetry.phase = "error";
    telemetry.errorMessage = msg;
    telemetry.totalElapsedMs = Math.round(performance.now() - startedAt);
    params.onTelemetry({ ...telemetry });
    throw new Error(msg);
  }

  if (!params.stream) {
    const data = (await resp.json()) as {
      choices?: Array<{
        message?: { content?: string; reasoning_content?: string; tool_calls?: ToolCall[] };
      }>;
      usage?: { prompt_tokens: number; completion_tokens: number; total_tokens: number };
    };
    const msgObj = data.choices?.[0]?.message;
    if (msgObj?.reasoning_content && params.onReasoningDelta) {
      params.onReasoningDelta(msgObj.reasoning_content);
    }
    if (msgObj?.tool_calls && msgObj.tool_calls.length > 0 && params.onToolCalls) {
      params.onToolCalls(msgObj.tool_calls);
    }
    const text = msgObj?.content || "";
    if (text) params.onDelta(text);
    telemetry.promptTokens = data.usage?.prompt_tokens || 0;
    telemetry.completionTokens = data.usage?.completion_tokens || 0;
    telemetry.totalTokens = data.usage?.total_tokens || telemetry.promptTokens + telemetry.completionTokens;
    telemetry.totalElapsedMs = Math.round(performance.now() - startedAt);
    telemetry.settledQuota = calculateEstimatedQuota(params.model, "default", telemetry.promptTokens, telemetry.completionTokens);
    telemetry.refundedQuota = Math.max(0, telemetry.reservedQuota - telemetry.settledQuota);
    telemetry.phase = "settled";
    params.onTelemetry({ ...telemetry });
    return telemetry;
  }

  telemetry.phase = "streaming";
  params.onTelemetry({ ...telemetry });

  const reader = resp.body?.getReader();
  if (!reader) {
    throw new Error("当前浏览器响应不支持流式读取");
  }

  const decoder = new TextDecoder();
  let buffer = "";
  let firstDeltaAt = 0;
  let chunkCount = 0;
  const toolAcc: Record<number, ToolCall> = {};

  while (true) {
    const { value, done } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    const lines = buffer.split(/\r?\n/);
    buffer = lines.pop() ?? "";

    for (const rawLine of lines) {
      const line = rawLine.trim();
      if (!line.startsWith("data:")) continue;
      const payload = line.slice(5).trim();
      if (!payload || payload === "[DONE]") continue;

      interface SSEChunkPayload {
        error?: { message?: string };
        choices?: Array<{
          delta?: { content?: string; reasoning_content?: string; tool_calls?: ToolCall[] };
        }>;
        usage?: { prompt_tokens: number; completion_tokens: number; total_tokens: number };
      }
      let chunk: SSEChunkPayload | null = null;
      try {
        chunk = JSON.parse(payload) as SSEChunkPayload;
      } catch {
        continue;
      }
      if (!chunk) continue;
      if (chunk.error?.message) {
        telemetry.phase = "error";
        telemetry.errorMessage = chunk.error.message;
        telemetry.totalElapsedMs = Math.round(performance.now() - startedAt);
        params.onTelemetry({ ...telemetry });
        throw new Error(chunk.error.message);
      }

      const d = chunk.choices?.[0]?.delta;
      const reasoningDelta = d?.reasoning_content || "";
      if (reasoningDelta && params.onReasoningDelta) {
        if (firstDeltaAt === 0) firstDeltaAt = performance.now();
        chunkCount++;
        params.onReasoningDelta(reasoningDelta);
      }
      if (d?.tool_calls && d.tool_calls.length > 0 && params.onToolCalls) {
        if (firstDeltaAt === 0) firstDeltaAt = performance.now();
        chunkCount++;
        for (const tc of d.tool_calls) {
          const idx = tc.index ?? 0;
          const prev = toolAcc[idx] || {
            index: idx,
            id: tc.id || "",
            type: tc.type || "function",
            function: { name: "", arguments: "" },
          };
          if (tc.id) prev.id = tc.id;
          if (tc.type) prev.type = tc.type;
          if (tc.function?.name) prev.function.name = (prev.function.name || "") + tc.function.name;
          if (tc.function?.arguments) prev.function.arguments = (prev.function.arguments || "") + tc.function.arguments;
          toolAcc[idx] = prev;
        }
        params.onToolCalls(Object.values(toolAcc));
      }

      const delta = d?.content || "";
      if (delta) {
        if (firstDeltaAt === 0) {
          firstDeltaAt = performance.now();
          if (telemetry.ttftMs === 0) {
            telemetry.ttftMs = Math.round(firstDeltaAt - startedAt);
          }
        }
        chunkCount++;
        params.onDelta(delta);
      }
      if (chunk.usage) {
        telemetry.promptTokens = chunk.usage.prompt_tokens;
        telemetry.completionTokens = chunk.usage.completion_tokens;
        telemetry.totalTokens = chunk.usage.total_tokens;
      }
      const elapsedGen = firstDeltaAt > 0 ? performance.now() - firstDeltaAt : 0;
      telemetry.totalElapsedMs = Math.round(performance.now() - startedAt);
      const denom = telemetry.completionTokens > 0 ? telemetry.completionTokens : chunkCount;
      telemetry.tpotMs = denom > 0 && elapsedGen > 0 ? Number((elapsedGen / denom).toFixed(1)) : 0;
      params.onTelemetry({ ...telemetry });
    }
  }

  telemetry.totalElapsedMs = Math.round(performance.now() - startedAt);
  if (telemetry.completionTokens === 0 && chunkCount > 0) {
    telemetry.completionTokens = chunkCount;
    telemetry.totalTokens = telemetry.promptTokens + telemetry.completionTokens;
  }
  telemetry.settledQuota = calculateEstimatedQuota(params.model, "default", telemetry.promptTokens, telemetry.completionTokens);
  telemetry.refundedQuota = Math.max(0, telemetry.reservedQuota - telemetry.settledQuota);
  telemetry.phase = "settled";
  params.onTelemetry({ ...telemetry });
  return telemetry;
}

export async function callEmbeddings(params: {
  apiKey: string;
  model: string;
  input: string[];
}): Promise<{ data: EmbeddingResponse; requestId: string; channelId: number; provider: string; ttftMs: number; reservedQuota: number }> {
  const resp = await fetch(`${API_BASE}/v1/embeddings`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      Authorization: `Bearer ${params.apiKey.trim()}`,
    },
    body: JSON.stringify({ model: params.model, input: params.input }),
  });
  const text = await resp.text();
  if (!resp.ok) {
    throw new Error(text || `HTTP ${resp.status}`);
  }
  return {
    data: JSON.parse(text) as EmbeddingResponse,
    requestId: resp.headers.get("X-FluxGate-Request-Id") || "",
    channelId: Number(resp.headers.get("X-FluxGate-Channel-Id") || 0),
    provider: resp.headers.get("X-FluxGate-Provider") || "",
    ttftMs: Number(resp.headers.get("X-FluxGate-TTFT-Ms") || 0),
    reservedQuota: Number(resp.headers.get("X-FluxGate-Reserved-Quota") || 0),
  };
}

export async function callRerank(params: {
  apiKey: string;
  model: string;
  query: string;
  documents: string[];
  topN?: number;
}): Promise<{ data: RerankResponse; requestId: string; channelId: number; provider: string; ttftMs: number; reservedQuota: number }> {
  const resp = await fetch(`${API_BASE}/v1/rerank`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      Authorization: `Bearer ${params.apiKey.trim()}`,
    },
    body: JSON.stringify({
      model: params.model,
      query: params.query,
      documents: params.documents,
      top_n: params.topN || params.documents.length,
      return_documents: true,
    }),
  });
  const text = await resp.text();
  if (!resp.ok) {
    throw new Error(text || `HTTP ${resp.status}`);
  }
  return {
    data: JSON.parse(text) as RerankResponse,
    requestId: resp.headers.get("X-FluxGate-Request-Id") || "",
    channelId: Number(resp.headers.get("X-FluxGate-Channel-Id") || 0),
    provider: resp.headers.get("X-FluxGate-Provider") || "",
    ttftMs: Number(resp.headers.get("X-FluxGate-TTFT-Ms") || 0),
    reservedQuota: Number(resp.headers.get("X-FluxGate-Reserved-Quota") || 0),
  };
}

export async function streamAnthropicMessages(params: {
  apiKey: string;
  model: string;
  system?: string;
  messages: Array<{ role: "user" | "assistant"; content: string }>;
  stream: boolean;
  maxTokens?: number;
  signal?: AbortSignal;
  onDelta: (deltaText: string) => void;
  onReasoningDelta?: (reasoningText: string) => void;
  onTelemetry: (telemetry: StreamTelemetry) => void;
}): Promise<StreamTelemetry> {
  const startedAt = performance.now();
  const telemetry: StreamTelemetry = {
    phase: "reserving",
    requestId: "",
    channelId: 0,
    provider: "",
    retryCount: 0,
    ttftMs: 0,
    tpotMs: 0,
    totalElapsedMs: 0,
    promptTokens: 0,
    completionTokens: 0,
    totalTokens: 0,
    reservedQuota: 0,
    settledQuota: 0,
    refundedQuota: 0,
  };
  params.onTelemetry({ ...telemetry });

  const body: Record<string, unknown> = {
    model: params.model,
    max_tokens: params.maxTokens && params.maxTokens > 0 ? params.maxTokens : 512,
    stream: params.stream,
    messages: params.messages,
  };
  if (params.system?.trim()) {
    body.system = params.system.trim();
  }

  const resp = await fetch(`${API_BASE}/v1/messages`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "x-api-key": params.apiKey.trim(),
      "anthropic-version": "2023-06-01",
    },
    body: JSON.stringify(body),
    signal: params.signal,
  });

  telemetry.requestId = resp.headers.get("X-FluxGate-Request-Id") || "";
  telemetry.channelId = Number(resp.headers.get("X-FluxGate-Channel-Id") || 0);
  telemetry.provider = resp.headers.get("X-FluxGate-Provider") || "";
  telemetry.retryCount = Number(resp.headers.get("X-FluxGate-Retry-Count") || 0);
  telemetry.ttftMs = Number(resp.headers.get("X-FluxGate-TTFT-Ms") || 0);
  telemetry.reservedQuota = Number(resp.headers.get("X-FluxGate-Reserved-Quota") || 0);

  if (!resp.ok) {
    const errText = await resp.text();
    let msg = `HTTP ${resp.status}`;
    try {
      const parsed = JSON.parse(errText) as { error?: { message?: string } };
      msg = parsed.error?.message || msg;
    } catch {
      if (errText) msg = errText;
    }
    telemetry.phase = "error";
    telemetry.errorMessage = msg;
    telemetry.totalElapsedMs = Math.round(performance.now() - startedAt);
    params.onTelemetry({ ...telemetry });
    throw new Error(msg);
  }

  if (!params.stream) {
    const data = (await resp.json()) as {
      content?: Array<{ type: string; text?: string; thinking?: string }>;
      usage?: { input_tokens?: number; output_tokens?: number };
    };
    for (const blk of data.content || []) {
      if (blk.type === "thinking" && blk.thinking && params.onReasoningDelta) {
        params.onReasoningDelta(blk.thinking);
      } else if (blk.type === "text" && blk.text) {
        params.onDelta(blk.text);
      }
    }
    telemetry.promptTokens = data.usage?.input_tokens || 0;
    telemetry.completionTokens = data.usage?.output_tokens || 0;
    telemetry.totalTokens = telemetry.promptTokens + telemetry.completionTokens;
    telemetry.totalElapsedMs = Math.round(performance.now() - startedAt);
    telemetry.settledQuota = calculateEstimatedQuota(params.model, "default", telemetry.promptTokens, telemetry.completionTokens);
    telemetry.refundedQuota = Math.max(0, telemetry.reservedQuota - telemetry.settledQuota);
    telemetry.phase = "settled";
    params.onTelemetry({ ...telemetry });
    return telemetry;
  }

  telemetry.phase = "streaming";
  params.onTelemetry({ ...telemetry });

  const reader = resp.body?.getReader();
  if (!reader) {
    throw new Error("当前浏览器响应不支持流式读取");
  }
  const decoder = new TextDecoder();
  let buffer = "";
  let firstDeltaAt = 0;

  while (true) {
    const { value, done } = await reader.read();
    if (done) break;
    buffer += decoder.decode(value, { stream: true });
    const lines = buffer.split(/\r?\n/);
    buffer = lines.pop() ?? "";

    for (const rawLine of lines) {
      const line = rawLine.trim();
      if (!line.startsWith("data:")) continue;
      const payload = line.slice(5).trim();
      if (!payload) continue;

      let ev: {
        type?: string;
        message?: { usage?: { input_tokens?: number } };
        delta?: { type?: string; text?: string; thinking?: string };
        usage?: { output_tokens?: number };
        error?: { message?: string };
      } | null = null;
      try {
        ev = JSON.parse(payload);
      } catch {
        continue;
      }
      if (!ev) continue;
      if (ev.type === "error" || ev.error?.message) {
        throw new Error(ev.error?.message || "Anthropic SSE stream error");
      }
      if (ev.type === "message_start" && ev.message?.usage?.input_tokens) {
        telemetry.promptTokens = ev.message.usage.input_tokens;
      } else if (ev.type === "content_block_delta" && ev.delta) {
        if (firstDeltaAt === 0) {
          firstDeltaAt = performance.now();
          if (telemetry.ttftMs === 0) {
            telemetry.ttftMs = Math.round(firstDeltaAt - startedAt);
          }
        }
        if (ev.delta.type === "thinking_delta" && ev.delta.thinking && params.onReasoningDelta) {
          params.onReasoningDelta(ev.delta.thinking);
        } else if (ev.delta.type === "text_delta" && ev.delta.text) {
          params.onDelta(ev.delta.text);
        }
      } else if (ev.type === "message_delta" && ev.usage?.output_tokens !== undefined) {
        telemetry.completionTokens = ev.usage.output_tokens;
      }
      telemetry.totalTokens = telemetry.promptTokens + telemetry.completionTokens;
      telemetry.totalElapsedMs = Math.round(performance.now() - startedAt);
      const elapsedGen = firstDeltaAt > 0 ? performance.now() - firstDeltaAt : 0;
      telemetry.tpotMs =
        telemetry.completionTokens > 0 && elapsedGen > 0
          ? Number((elapsedGen / telemetry.completionTokens).toFixed(1))
          : 0;
      params.onTelemetry({ ...telemetry });
    }
  }

  telemetry.totalElapsedMs = Math.round(performance.now() - startedAt);
  telemetry.settledQuota = calculateEstimatedQuota(params.model, "default", telemetry.promptTokens, telemetry.completionTokens);
  telemetry.refundedQuota = Math.max(0, telemetry.reservedQuota - telemetry.settledQuota);
  telemetry.phase = "settled";
  params.onTelemetry({ ...telemetry });
  return telemetry;
}

export async function callImageGenerations(params: {
  apiKey: string;
  model: string;
  prompt: string;
  n: number;
  size: string;
  quality: string;
}): Promise<{ data: ImageGenerationResponse; requestId: string; channelId: number; provider: string; ttftMs: number; reservedQuota: number }> {
  const resp = await fetch(`${API_BASE}/v1/images/generations`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      Authorization: `Bearer ${params.apiKey.trim()}`,
    },
    body: JSON.stringify({
      model: params.model,
      prompt: params.prompt,
      n: params.n,
      size: params.size,
      quality: params.quality,
      response_format: "url",
    }),
  });
  const text = await resp.text();
  if (!resp.ok) {
    throw new Error(text || `HTTP ${resp.status}`);
  }
  return {
    data: JSON.parse(text) as ImageGenerationResponse,
    requestId: resp.headers.get("X-FluxGate-Request-Id") || "",
    channelId: Number(resp.headers.get("X-FluxGate-Channel-Id") || 0),
    provider: resp.headers.get("X-FluxGate-Provider") || "",
    ttftMs: Number(resp.headers.get("X-FluxGate-TTFT-Ms") || 0),
    reservedQuota: Number(resp.headers.get("X-FluxGate-Reserved-Quota") || 0),
  };
}

export async function callAudioSpeech(params: {
  apiKey: string;
  model: string;
  input: string;
  voice: string;
}): Promise<{ blob: Blob; contentType: string; requestId: string; channelId: number; provider: string; ttftMs: number; reservedQuota: number }> {
  const resp = await fetch(`${API_BASE}/v1/audio/speech`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      Authorization: `Bearer ${params.apiKey.trim()}`,
    },
    body: JSON.stringify({
      model: params.model,
      input: params.input,
      voice: params.voice,
    }),
  });
  if (!resp.ok) {
    const errText = await resp.text();
    throw new Error(errText || `HTTP ${resp.status}`);
  }
  return {
    blob: await resp.blob(),
    contentType: resp.headers.get("Content-Type") || "audio/wav",
    requestId: resp.headers.get("X-FluxGate-Request-Id") || "",
    channelId: Number(resp.headers.get("X-FluxGate-Channel-Id") || 0),
    provider: resp.headers.get("X-FluxGate-Provider") || "",
    ttftMs: Number(resp.headers.get("X-FluxGate-TTFT-Ms") || 0),
    reservedQuota: Number(resp.headers.get("X-FluxGate-Reserved-Quota") || 0),
  };
}

export async function callAudioTranscriptions(params: {
  apiKey: string;
  model: string;
  file: Blob;
  filename: string;
}): Promise<{ data: AudioTranscriptionResponse; requestId: string; channelId: number; provider: string; ttftMs: number; reservedQuota: number }> {
  const form = new FormData();
  form.append("model", params.model);
  form.append("response_format", "verbose_json");
  form.append("file", params.file, params.filename);

  const resp = await fetch(`${API_BASE}/v1/audio/transcriptions`, {
    method: "POST",
    headers: {
      Authorization: `Bearer ${params.apiKey.trim()}`,
    },
    body: form,
  });
  const text = await resp.text();
  if (!resp.ok) {
    throw new Error(text || `HTTP ${resp.status}`);
  }
  return {
    data: JSON.parse(text) as AudioTranscriptionResponse,
    requestId: resp.headers.get("X-FluxGate-Request-Id") || "",
    channelId: Number(resp.headers.get("X-FluxGate-Channel-Id") || 0),
    provider: resp.headers.get("X-FluxGate-Provider") || "",
    ttftMs: Number(resp.headers.get("X-FluxGate-TTFT-Ms") || 0),
    reservedQuota: Number(resp.headers.get("X-FluxGate-Reserved-Quota") || 0),
  };
}

export async function bootstrapDemoTopology(): Promise<{ rawKey: string; channelsCreated: number }> {
  const existingChannels = await listChannels();
  let created = 0;
  if (existingChannels.length === 0) {
    await createChannel({
      name: "mock-openai-primary",
      provider_type: "openai",
      base_url: "http://127.0.0.1:19090",
      api_key: "sk-mock-openai-primary",
      models: [
        "gpt-4o",
        "gpt-4o-mini",
        "deepseek-chat",
        "deepseek-reasoner",
        "text-embedding-3-small",
        "bge-reranker-v2-m3",
        "dall-e-3",
        "gpt-image-1",
        "tts-1",
        "tts-1-hd",
        "whisper-1",
      ],
      tier_groups: ["default", "vip", "enterprise"],
      priority: 10,
      weight: 100,
    });
    await createChannel({
      name: "mock-claude-backup",
      provider_type: "anthropic",
      base_url: "http://127.0.0.1:19090",
      api_key: "sk-mock-anthropic-backup",
      models: ["gpt-4o", "claude-3-5-sonnet"],
      model_mapping: { "gpt-4o": "claude-3-5-sonnet-latest" },
      tier_groups: ["default", "vip", "enterprise"],
      priority: 5,
      weight: 100,
    });
    created = 2;
  }

  const existingKeys = await listAPIKeys(1);
  let rawKey = getSavedPlaygroundKey();
  if (!rawKey || existingKeys.length === 0) {
    const keyRes = await createAPIKey({
      tenant_id: 1,
      name: "demo-playground-key",
      rpm_limit: 300,
      tpm_limit: 500000,
      max_inflight: 30,
    });
    rawKey = keyRes.raw_key;
    setSavedPlaygroundKey(rawKey);
  }
  return { rawKey, channelsCreated: created };
}
