import type {
  APIKey,
  Channel,
  ChannelRuntimeStat,
  ChatMessage,
  CreateAPIKeyResponse,
  HealthStatus,
  MetricsOverview,
  QuotaLedgerEntry,
  StreamTelemetry,
  Tenant,
  UsageLog,
} from "./types";

const API_BASE = (process.env.NEXT_PUBLIC_API_BASE || "http://127.0.0.1:8080").replace(/\/+$/, "");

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
    throw new ApiError(401, "unauthorized", "Admin session expired");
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
  if (!resp.ok) throw new Error(`Health check failed: ${resp.status}`);
  return (await resp.json()) as HealthStatus;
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
}): Promise<Tenant> {
  return adminFetch<Tenant>("/api/admin/tenants", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export async function updateTenant(
  id: number,
  payload: Partial<Pick<Tenant, "name" | "tier_group" | "status" | "rpm_limit" | "tpm_limit" | "max_inflight">>,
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
  rpm_limit?: number;
  tpm_limit?: number;
  max_inflight?: number;
}): Promise<CreateAPIKeyResponse> {
  return adminFetch<CreateAPIKeyResponse>("/api/admin/api-keys", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export async function updateAPIKey(
  id: number,
  payload: Partial<Pick<APIKey, "name" | "status" | "quota_limit" | "rpm_limit" | "tpm_limit" | "max_inflight">>,
): Promise<APIKey> {
  return adminFetch<APIKey>(`/api/admin/api-keys/${id}`, {
    method: "PATCH",
    body: JSON.stringify(payload),
  });
}

export async function deleteAPIKey(id: number): Promise<void> {
  await adminFetch(`/api/admin/api-keys/${id}`, { method: "DELETE" });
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
  name: string;
  provider_type: string;
  base_url: string;
  api_key: string;
  models: string[];
  model_mapping?: Record<string, string>;
  tier_groups: string[];
  priority: number;
  weight: number;
}): Promise<Channel> {
  return adminFetch<Channel>("/api/admin/channels", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export async function updateChannel(
  id: number,
  payload: {
    name?: string;
    provider_type?: string;
    base_url?: string;
    api_key?: string;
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

export async function fetchMetricsOverview(hours = 24): Promise<MetricsOverview> {
  return adminFetch<MetricsOverview>(`/api/admin/metrics/overview?hours=${hours}`);
}

export async function listUsageLogs(params: { tenantId?: number; channelId?: number; limit?: number } = {}): Promise<UsageLog[]> {
  const q = new URLSearchParams();
  if (params.tenantId) q.set("tenant_id", String(params.tenantId));
  if (params.channelId) q.set("channel_id", String(params.channelId));
  if (params.limit) q.set("limit", String(params.limit));
  const qs = q.toString();
  const res = await adminFetch<{ items: UsageLog[] }>(`/api/admin/logs${qs ? `?${qs}` : ""}`);
  return res.items || [];
}

export async function listLedgerEntries(tenantId?: number, limit = 50): Promise<QuotaLedgerEntry[]> {
  const q = new URLSearchParams({ limit: String(limit) });
  if (tenantId) q.set("tenant_id", String(tenantId));
  const res = await adminFetch<{ items: QuotaLedgerEntry[] }>(`/api/admin/ledger?${q.toString()}`);
  return res.items || [];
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
  mockHeaders?: Record<string, string>;
  signal?: AbortSignal;
  onDelta: (deltaText: string) => void;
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
    messages: params.messages,
    stream: params.stream,
  };
  if (params.stream) {
    body.stream_options = { include_usage: true };
  }
  if (params.maxTokens && params.maxTokens > 0) {
    body.max_tokens = params.maxTokens;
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
      choices?: Array<{ message?: { content?: string } }>;
      usage?: { prompt_tokens: number; completion_tokens: number; total_tokens: number };
    };
    const text = data.choices?.[0]?.message?.content || "";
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
    throw new Error("ReadableStream not available in browser response");
  }

  const decoder = new TextDecoder();
  let buffer = "";
  let firstDeltaAt = 0;
  let chunkCount = 0;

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
        choices?: Array<{ delta?: { content?: string } }>;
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

      const delta = chunk.choices?.[0]?.delta?.content || "";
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

export async function bootstrapDemoTopology(): Promise<{ rawKey: string; channelsCreated: number }> {
  const existingChannels = await listChannels();
  let created = 0;
  if (existingChannels.length === 0) {
    await createChannel({
      name: "mock-openai-primary",
      provider_type: "openai",
      base_url: "http://127.0.0.1:19090",
      api_key: "sk-mock-openai-primary",
      models: ["gpt-4o", "gpt-4o-mini", "deepseek-chat"],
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

  let rawKey = getSavedPlaygroundKey();
  if (!rawKey) {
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
