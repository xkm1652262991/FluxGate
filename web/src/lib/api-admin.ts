import type {
  APIKey,
  APIKeyAccessCheckResult,
  AlertEvent,
  AlertRule,
  Channel,
  ChannelModelsDiscoverResult,
  ChannelRuntimeStat,
  ChannelTestResult,
  CreateAPIKeyResponse,
  EnsureDefaultPricingsResponse,
  FetchChannelModelsOptions,
  HealthStatus,
  MetricsOverview,
  ModelCatalogResponse,
  ModelPricing,
  PreviewChannelModelsPayload,
  ProviderCredential,
  QuotaLedgerEntry,
  RegisterModelPayload,
  RegisterModelResponse,
  RevealAPIKeyResponse,
  RevealChannelKeyResponse,
  RevealCredentialResponse,
  Tenant,
  UsageLog,
} from "./types";
import { API_BASE, ApiError, adminFetch, clearAdminToken, getAdminToken, setAdminToken } from "./api-client";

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

