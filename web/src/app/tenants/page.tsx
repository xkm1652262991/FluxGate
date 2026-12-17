"use client";

import { useCallback, useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { CalendarClock, Check, Clock, Coins, Copy, Eye, EyeOff, KeyRound, Plus, RotateCcw, ShieldCheck, SlidersHorizontal, TerminalSquare, Trash2, X } from "lucide-react";

import { AppShell } from "@/components/AppShell";
import {
  createAPIKey,
  createTenant,
  deleteAPIKey,
  grantTenantQuota,
  listAPIKeys,
  listLedgerEntries,
  listModelsCatalog,
  listTenants,
  listUsageLogs,
  revealAPIKey,
  rotateAPIKey,
  setSavedPlaygroundKey,
  testAPIKeyAccess,
  updateAPIKey,
  updateTenant,
} from "@/lib/api";
import { copyToClipboard } from "@/lib/clipboard";
import {
  MICRO_QUOTA_PER_USD,
  formatDateTime,
  formatMicroQuota,
  formatNumber,
  formatTime,
  formatUSD,
} from "@/lib/format";
import type { APIKey, APIKeyAccessCheckResult, QuotaLedgerEntry, Tenant, UsageLog } from "@/lib/types";

function budgetPeriodLabel(period: string | undefined): string {
  if (period === "daily") return "每日重置";
  if (period === "monthly") return "每月重置";
  return "未启用上限";
}

function toDatetimeLocalValue(iso?: string | null): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function addDaysLocal(days: number): string {
  const d = new Date(Date.now() + days * 86400_000);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

function mergeAllowedModels(selected: string[], customText: string): string[] {
  const out = new Set<string>(selected.map((s) => s.trim()).filter(Boolean));
  for (const part of customText.split(",")) {
    const trimmed = part.trim();
    if (trimmed) out.add(trimmed);
  }
  return Array.from(out);
}

interface KeyScopeAndExpiryProps {
  catalogModels: string[];
  selectedModels: string[];
  onChangeSelectedModels: (next: string[]) => void;
  customModelsText: string;
  onChangeCustomModelsText: (next: string) => void;
  expiresLocal: string;
  onChangeExpiresLocal: (next: string) => void;
  inputCls: string;
}

function KeyScopeAndExpiryFields({
  catalogModels,
  selectedModels,
  onChangeSelectedModels,
  customModelsText,
  onChangeCustomModelsText,
  expiresLocal,
  onChangeExpiresLocal,
  inputCls,
}: KeyScopeAndExpiryProps) {
  const allChipModels = Array.from(new Set([...catalogModels, ...selectedModels]));
  const toggleModel = (m: string) => {
    onChangeSelectedModels(
      selectedModels.includes(m) ? selectedModels.filter((x) => x !== m) : [...selectedModels, m],
    );
  };

  return (
    <div className="space-y-3 rounded-xl border border-slate-200 bg-slate-50/70 p-3 dark:border-slate-800 dark:bg-[#090d16]">
      <div>
        <div className="mb-1.5 flex items-center justify-between gap-2">
          <span className="font-medium text-slate-700 dark:text-slate-200">
            模型访问白名单（{selectedModels.length === 0 && !customModelsText.trim() ? "当前不限制全部模型" : `已限 ${selectedModels.length} 个模型`}）
          </span>
          <button
            type="button"
            onClick={() => {
              onChangeSelectedModels([]);
              onChangeCustomModelsText("");
            }}
            className={`rounded border px-2 py-0.5 text-[10px] font-medium ${
              selectedModels.length === 0 && !customModelsText.trim()
                ? "border-emerald-500 bg-emerald-50 text-emerald-700 dark:bg-emerald-500/20 dark:text-emerald-300"
                : "border-slate-200 bg-white text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300"
            }`}
          >
            不限制（全部已上线模型）
          </button>
        </div>

        {allChipModels.length > 0 && (
          <div className="mb-2 flex max-h-28 flex-wrap gap-1 overflow-y-auto py-0.5">
            {allChipModels.map((m) => {
              const active = selectedModels.includes(m);
              return (
                <button
                  key={m}
                  type="button"
                  onClick={() => toggleModel(m)}
                  className={`rounded border px-2 py-0.5 font-mono text-[10px] transition ${
                    active
                      ? "border-indigo-500 bg-indigo-600 text-white"
                      : "border-slate-200 bg-white text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300"
                  }`}
                >
                  {m}
                </button>
              );
            })}
          </div>
        )}

        <input
          value={customModelsText}
          onChange={(e) => onChangeCustomModelsText(e.target.value)}
          placeholder="附加手动模型 ID（英文逗号分隔，如 custom-llm-v1）"
          className={`${inputCls} font-mono`}
        />
      </div>

      <div>
        <div className="mb-1.5 flex flex-wrap items-center justify-between gap-2">
          <span className="font-medium text-slate-700 dark:text-slate-200">密钥有效期（Expires At）</span>
          <div className="flex flex-wrap gap-1">
            {[
              { label: "永不过期", days: 0 },
              { label: "7天", days: 7 },
              { label: "30天", days: 30 },
              { label: "90天", days: 90 },
            ].map((preset) => (
              <button
                key={preset.label}
                type="button"
                onClick={() => onChangeExpiresLocal(preset.days === 0 ? "" : addDaysLocal(preset.days))}
                className={`rounded border px-2 py-0.5 text-[10px] font-medium ${
                  (preset.days === 0 && !expiresLocal) || false
                    ? "border-indigo-500 bg-indigo-50 text-indigo-700 dark:bg-indigo-500/20 dark:text-indigo-200"
                    : "border-slate-200 bg-white text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300"
                }`}
              >
                {preset.label}
              </button>
            ))}
          </div>
        </div>
        <input
          type="datetime-local"
          value={expiresLocal}
          onChange={(e) => onChangeExpiresLocal(e.target.value)}
          className={inputCls}
        />
      </div>
    </div>
  );
}

const SELECTED_TENANT_STORAGE = "fluxgate_selected_tenant_id";

function readPersistedTenantId(): number | null {
  if (typeof window === "undefined") return null;
  const fromQuery = new URLSearchParams(window.location.search).get("tenant_id");
  if (fromQuery) {
    const parsed = Number(fromQuery);
    if (Number.isInteger(parsed) && parsed > 0) return parsed;
  }
  const saved = window.localStorage.getItem(SELECTED_TENANT_STORAGE);
  if (saved) {
    const parsed = Number(saved);
    if (Number.isInteger(parsed) && parsed > 0) return parsed;
  }
  return null;
}

function persistTenantId(id: number): void {
  if (typeof window === "undefined" || !Number.isInteger(id) || id <= 0) return;
  window.localStorage.setItem(SELECTED_TENANT_STORAGE, String(id));
  const url = new URL(window.location.href);
  if (url.searchParams.get("tenant_id") !== String(id)) {
    url.searchParams.set("tenant_id", String(id));
    window.history.replaceState(null, "", url.toString());
  }
}

export default function TenantsPage() {
  const router = useRouter();
  const [tenants, setTenants] = useState<Tenant[]>([]);
  const [selectedTenantId, setSelectedTenantId] = useState<number | null>(null);
  const [keys, setKeys] = useState<APIKey[]>([]);
  const [ledger, setLedger] = useState<QuotaLedgerEntry[]>([]);
  const [logs, setLogs] = useState<UsageLog[]>([]);
  const [tab, setTab] = useState<"ledger" | "logs">("ledger");

  const [revealedKey, setRevealedKey] = useState<string>("");
  const [copied, setCopied] = useState(false);
  const [copiedKeyId, setCopiedKeyId] = useState<number | null>(null);
  const [revealedMap, setRevealedMap] = useState<Record<number, string>>({});
  const [busyKeyId, setBusyKeyId] = useState<number | null>(null);
  const [keyNotice, setKeyNotice] = useState("");
  const [error, setError] = useState("");

  // Create tenant modal
  const [showNewTenant, setShowNewTenant] = useState(false);
  const [tenantName, setTenantName] = useState("");
  const [tenantTier, setTenantTier] = useState("default");
  const [tenantUSD, setTenantUSD] = useState(20);
  const [tenantBudgetPeriod, setTenantBudgetPeriod] = useState<"none" | "daily" | "monthly">("none");
  const [tenantBudgetUSD, setTenantBudgetUSD] = useState(5);

  // Edit active tenant budget/limits modal
  const [showEditTenantBudget, setShowEditTenantBudget] = useState(false);
  const [editTenantPeriod, setEditTenantPeriod] = useState<"none" | "daily" | "monthly">("none");
  const [editTenantBudgetUSD, setEditTenantBudgetUSD] = useState(5);
  const [editTenantRPM, setEditTenantRPM] = useState(600);
  const [editTenantTPM, setEditTenantTPM] = useState(500000);
  const [editTenantInf, setEditTenantInf] = useState(50);

  // Grant quota modal
  const [showGrant, setShowGrant] = useState(false);
  const [grantUSD, setGrantUSD] = useState(10);

  // Create API key modal
  const [showNewKey, setShowNewKey] = useState(false);
  const [keyName, setKeyName] = useState("app-service-key");
  const [keyRPM, setKeyRPM] = useState(120);
  const [keyTPM, setKeyTPM] = useState(100000);
  const [keyMaxInf, setKeyMaxInf] = useState(20);
  const [keyCap, setKeyCap] = useState(-1);
  const [keyBudgetPeriod, setKeyBudgetPeriod] = useState<"none" | "daily" | "monthly">("none");
  const [keyBudgetUSD, setKeyBudgetUSD] = useState(2);
  const [keyAllowedModels, setKeyAllowedModels] = useState<string[]>([]);
  const [keyCustomModels, setKeyCustomModels] = useState("");
  const [keyExpiresLocal, setKeyExpiresLocal] = useState("");

  // Edit API key budget/limits/permissions modal
  const [editingKey, setEditingKey] = useState<APIKey | null>(null);
  const [editKeyPeriod, setEditKeyPeriod] = useState<"none" | "daily" | "monthly">("none");
  const [editKeyBudgetUSD, setEditKeyBudgetUSD] = useState(0);
  const [editKeyCap, setEditKeyCap] = useState(-1);
  const [editKeyRPM, setEditKeyRPM] = useState(120);
  const [editKeyTPM, setEditKeyTPM] = useState(100000);
  const [editKeyInf, setEditKeyInf] = useState(20);
  const [editKeyAllowedModels, setEditKeyAllowedModels] = useState<string[]>([]);
  const [editKeyCustomModels, setEditKeyCustomModels] = useState("");
  const [editKeyExpiresLocal, setEditKeyExpiresLocal] = useState("");

  // Catalog models & API key live access check
  const [catalogModels, setCatalogModels] = useState<string[]>([]);
  const [accessCheckingId, setAccessCheckingId] = useState<number | null>(null);
  const [accessCheckResult, setAccessCheckResult] = useState<APIKeyAccessCheckResult | null>(null);

  const selectTenant = useCallback((id: number) => {
    setSelectedTenantId(id);
    persistTenantId(id);
  }, []);

  const loadAll = useCallback(async (overrideTenantId?: number) => {
    try {
      const ts = await listTenants();
      setTenants(ts);
      const desiredId = overrideTenantId ?? selectedTenantId ?? readPersistedTenantId();
      const activeId =
        (desiredId != null ? ts.find((t) => t.id === desiredId)?.id : undefined) ??
        ts[0]?.id ??
        1;
      if (activeId !== selectedTenantId) {
        setSelectedTenantId(activeId);
      }
      persistTenantId(activeId);
      const [ks, ld, lg, cat] = await Promise.all([
        listAPIKeys(activeId),
        listLedgerEntries(activeId, 30),
        listUsageLogs({ tenantId: activeId, limit: 30 }),
        listModelsCatalog(),
      ]);
      setKeys(ks);
      setLedger(ld);
      setLogs(lg);
      setCatalogModels(Array.from(new Set((cat.items || []).map((m) => m.model))));
      setError("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "加载租户配额账本失败");
    }
  }, [selectedTenantId]);

  useEffect(() => {
    void loadAll();
    const timer = setInterval(() => void loadAll(), 5000);
    return () => clearInterval(timer);
  }, [loadAll]);

  const activeTenant = tenants.find((t) => t.id === selectedTenantId);

  const openEditTenantModal = () => {
    if (!activeTenant) return;
    const p = activeTenant.budget_period === "daily" || activeTenant.budget_period === "monthly" ? activeTenant.budget_period : "none";
    setEditTenantPeriod(p);
    setEditTenantBudgetUSD(
      activeTenant.budget_limit_quota > 0
        ? Number((activeTenant.budget_limit_quota / MICRO_QUOTA_PER_USD).toFixed(4))
        : 5,
    );
    setEditTenantRPM(activeTenant.rpm_limit);
    setEditTenantTPM(activeTenant.tpm_limit);
    setEditTenantInf(activeTenant.max_inflight);
    setShowEditTenantBudget(true);
  };

  const openEditKeyModal = (k: APIKey) => {
    const p = k.budget_period === "daily" || k.budget_period === "monthly" ? k.budget_period : "none";
    setEditingKey(k);
    setEditKeyPeriod(p);
    setEditKeyBudgetUSD(
      k.budget_limit_quota > 0 ? Number((k.budget_limit_quota / MICRO_QUOTA_PER_USD).toFixed(4)) : 2,
    );
    setEditKeyCap(k.quota_limit);
    setEditKeyRPM(k.rpm_limit);
    setEditKeyTPM(k.tpm_limit);
    setEditKeyInf(k.max_inflight);
    setEditKeyAllowedModels(k.allowed_models || []);
    setEditKeyCustomModels("");
    setEditKeyExpiresLocal(toDatetimeLocalValue(k.expires_at));
  };

  const handleCreateTenant = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      const created = await createTenant({
        name: tenantName,
        tier_group: tenantTier,
        total_quota: Math.round(tenantUSD * MICRO_QUOTA_PER_USD),
        rpm_limit: 600,
        tpm_limit: 500000,
        max_inflight: 50,
        budget_period: tenantBudgetPeriod,
        budget_limit_quota:
          tenantBudgetPeriod === "none" ? 0 : Math.max(0, Math.round(tenantBudgetUSD * MICRO_QUOTA_PER_USD)),
      });
      setShowNewTenant(false);
      setTenantName("");
      setTenantBudgetPeriod("none");
      selectTenant(created.id);
      await loadAll(created.id);
    } catch (err) {
      setError(err instanceof Error ? err.message : "创建租户失败");
    }
  };

  const handleUpdateTenantBudget = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeTenant) return;
    try {
      await updateTenant(activeTenant.id, {
        budget_period: editTenantPeriod,
        budget_limit_quota:
          editTenantPeriod === "none" ? 0 : Math.max(0, Math.round(editTenantBudgetUSD * MICRO_QUOTA_PER_USD)),
        rpm_limit: Number(editTenantRPM),
        tpm_limit: Number(editTenantTPM),
        max_inflight: Number(editTenantInf),
      });
      setShowEditTenantBudget(false);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "更新租户周期预算失败");
    }
  };

  const handleGrantQuota = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeTenant) return;
    try {
      await grantTenantQuota(activeTenant.id, Math.round(grantUSD * MICRO_QUOTA_PER_USD));
      setShowGrant(false);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "授信充值失败");
    }
  };

  const handleCreateKey = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeTenant) return;
    try {
      const allowedModels = mergeAllowedModels(keyAllowedModels, keyCustomModels);
      const res = await createAPIKey({
        tenant_id: activeTenant.id,
        name: keyName,
        quota_limit: Number(keyCap),
        allowed_models: allowedModels,
        ...(keyExpiresLocal ? { expires_at: new Date(keyExpiresLocal).toISOString() } : {}),
        rpm_limit: Number(keyRPM),
        tpm_limit: Number(keyTPM),
        max_inflight: Number(keyMaxInf),
        budget_period: keyBudgetPeriod,
        budget_limit_quota:
          keyBudgetPeriod === "none" ? 0 : Math.max(0, Math.round(keyBudgetUSD * MICRO_QUOTA_PER_USD)),
      });
      setRevealedKey(res.raw_key);
      setRevealedMap((prev) => ({ ...prev, [res.api_key.id]: res.raw_key }));
      setSavedPlaygroundKey(res.raw_key);
      setShowNewKey(false);
      setKeyBudgetPeriod("none");
      setKeyAllowedModels([]);
      setKeyCustomModels("");
      setKeyExpiresLocal("");
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "签发 API 密钥失败");
    }
  };

  const handleCopyAPIKey = async (k: APIKey) => {
    setError("");
    setBusyKeyId(k.id);
    try {
      let raw = revealedMap[k.id];
      if (!raw) {
        const res = await revealAPIKey(k.id);
        raw = res.raw_key;
        setRevealedMap((prev) => ({ ...prev, [k.id]: raw }));
      }
      const ok = await copyToClipboard(raw);
      if (!ok) {
        setRevealedKey(raw);
        setKeyNotice(`已在上方展示密钥「${k.name}」，请手动复制`);
        return;
      }
      setCopiedKeyId(k.id);
      setKeyNotice(`已复制客户端密钥「${k.name}」(${k.key_prefix}••••)`);
      setTimeout(() => setCopiedKeyId((cur) => (cur === k.id ? null : cur)), 1800);
      setTimeout(() => setKeyNotice(""), 2800);
    } catch (err) {
      setError(err instanceof Error ? err.message : "获取并复制密钥失败");
    } finally {
      setBusyKeyId(null);
    }
  };

  const handleToggleRevealAPIKey = async (k: APIKey) => {
    setError("");
    if (revealedMap[k.id]) {
      setRevealedMap((prev) => {
        const next = { ...prev };
        delete next[k.id];
        return next;
      });
      return;
    }
    setBusyKeyId(k.id);
    try {
      const res = await revealAPIKey(k.id);
      setRevealedMap((prev) => ({ ...prev, [k.id]: res.raw_key }));
    } catch (err) {
      setError(err instanceof Error ? err.message : "解密查看密钥失败");
    } finally {
      setBusyKeyId(null);
    }
  };

  const handleLoadPlaygroundWithKey = async (k: APIKey) => {
    setError("");
    setBusyKeyId(k.id);
    try {
      let raw = revealedMap[k.id];
      if (!raw) {
        const res = await revealAPIKey(k.id);
        raw = res.raw_key;
      }
      setSavedPlaygroundKey(raw);
      router.push("/playground");
    } catch (err) {
      setError(err instanceof Error ? err.message : "带入演练场失败");
    } finally {
      setBusyKeyId(null);
    }
  };

  const handleRotateAPIKey = async (k: APIKey) => {
    setError("");
    setBusyKeyId(k.id);
    try {
      const res = await rotateAPIKey(k.id);
      setRevealedKey(res.raw_key);
      setRevealedMap((prev) => ({ ...prev, [k.id]: res.raw_key }));
      setSavedPlaygroundKey(res.raw_key);
      const ok = await copyToClipboard(res.raw_key);
      if (ok) {
        setCopied(true);
        setCopiedKeyId(k.id);
        setTimeout(() => setCopied(false), 1800);
        setTimeout(() => setCopiedKeyId((cur) => (cur === k.id ? null : cur)), 1800);
      }
      setKeyNotice(`已为「${k.name}」重置密钥${ok ? "并自动复制到剪贴板" : ""}`);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "重置密钥失败");
    } finally {
      setBusyKeyId(null);
    }
  };

  const handleUpdateKeyBudget = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!editingKey) return;
    try {
      const allowedModels = mergeAllowedModels(editKeyAllowedModels, editKeyCustomModels);
      await updateAPIKey(editingKey.id, {
        quota_limit: Number(editKeyCap),
        rpm_limit: Number(editKeyRPM),
        tpm_limit: Number(editKeyTPM),
        max_inflight: Number(editKeyInf),
        budget_period: editKeyPeriod,
        budget_limit_quota:
          editKeyPeriod === "none" ? 0 : Math.max(0, Math.round(editKeyBudgetUSD * MICRO_QUOTA_PER_USD)),
        allowed_models: allowedModels,
        ...(editKeyExpiresLocal
          ? { expires_at: new Date(editKeyExpiresLocal).toISOString() }
          : { clear_expires_at: true }),
      });
      setEditingKey(null);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "更新密钥预算与权限配置失败");
    }
  };

  const handleTestKeyAccess = async (k: APIKey) => {
    setError("");
    setAccessCheckingId(k.id);
    try {
      const res = await testAPIKeyAccess(k.id);
      setAccessCheckResult(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : "密钥权限探测失败");
    } finally {
      setAccessCheckingId(null);
    }
  };

  const dbAvail = activeTenant ? activeTenant.total_quota - activeTenant.used_quota : 0;
  const redisAvail = activeTenant?.runtime_available ?? dbAvail;
  const redisFrozen = activeTenant?.runtime_frozen ?? 0;
  const usedPct =
    activeTenant && activeTenant.total_quota > 0
      ? Math.min(100, (activeTenant.used_quota / activeTenant.total_quota) * 100)
      : 0;

  const tenantBudgetEnabled =
    activeTenant &&
    (activeTenant.budget_period === "daily" || activeTenant.budget_period === "monthly") &&
    activeTenant.budget_limit_quota > 0;
  const tenantBudgetUsed = activeTenant
    ? (activeTenant.runtime_budget_used ?? activeTenant.budget_used_quota ?? 0) +
      (activeTenant.runtime_budget_frozen ?? 0)
    : 0;
  const tenantBudgetPct =
    tenantBudgetEnabled && activeTenant.budget_limit_quota > 0
      ? Math.min(100, (tenantBudgetUsed / activeTenant.budget_limit_quota) * 100)
      : 0;

  const inputCls =
    "w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white disabled:opacity-40 dark:border-slate-700 dark:bg-[#090d16] dark:text-white dark:focus:bg-[#090d16]";

  return (
    <AppShell>
      <div className="space-y-6">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div>
            <h1 className="text-2xl font-semibold tracking-tight text-slate-900 dark:text-white">企业租户与分布式配额账本</h1>
            <p className="text-sm text-slate-500 dark:text-slate-400">
              实时对照 Redis 热余额、流式预冻结金额、自动清零周期预算与数据库不可变结算账本
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <select
              value={selectedTenantId ?? ""}
              onChange={(e) => selectTenant(Number(e.target.value))}
              className="rounded-lg border border-slate-200 bg-white px-3 py-2 text-xs font-medium text-slate-900 shadow-sm outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#0f1624] dark:text-white dark:shadow-none"
            >
              {tenants.map((t) => (
                <option key={t.id} value={t.id}>
                  #{t.id} {t.name} ({t.tier_group})
                </option>
              ))}
            </select>
            <button
              type="button"
              onClick={openEditTenantModal}
              className="inline-flex items-center gap-1.5 rounded-lg border border-indigo-200 bg-indigo-50 px-3 py-2 text-xs font-semibold text-indigo-700 hover:bg-indigo-100 dark:border-indigo-500/40 dark:bg-indigo-500/15 dark:text-indigo-200 dark:hover:bg-indigo-500/25"
            >
              <CalendarClock className="h-3.5 w-3.5" />
              预算设置
            </button>
            <button
              type="button"
              onClick={() => setShowGrant(true)}
              className="inline-flex items-center gap-1.5 rounded-lg border border-emerald-200 bg-emerald-50 px-3 py-2 text-xs font-semibold text-emerald-700 hover:bg-emerald-100 dark:border-emerald-500/40 dark:bg-emerald-500/15 dark:text-emerald-200 dark:hover:bg-emerald-500/25"
            >
              <Coins className="h-3.5 w-3.5" />
              授信充值
            </button>
            <button
              type="button"
              onClick={() => setShowNewTenant(true)}
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 py-2 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-[#0f1624] dark:text-slate-200 dark:hover:bg-slate-800"
            >
              <Plus className="h-3.5 w-3.5" />
              新建租户
            </button>
          </div>
        </div>

        {error && (
          <div className="rounded-xl border border-rose-200 bg-rose-50 px-4 py-3 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-300">
            {error}
          </div>
        )}
        {keyNotice && (
          <div className="rounded-xl border border-emerald-200 bg-emerald-50 px-4 py-2.5 text-xs text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-300">
            {keyNotice}
          </div>
        )}

        {/* Four-Card Quota & Periodic Budget Banner */}
        {activeTenant && (
          <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-4">
            <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
              <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
                <span>Redis 实时可用余额</span>
                <span className="rounded bg-indigo-50 px-1.5 py-0.5 text-[10px] font-medium text-indigo-700 dark:bg-indigo-500/15 dark:text-indigo-300">
                  {activeTenant.runtime_available !== undefined ? "Lua 热缓存" : "冷态（镜像库）"}
                </span>
              </div>
              <div className="mt-2 text-2xl font-semibold text-slate-900 tabular-nums dark:text-white">{formatUSD(redisAvail)}</div>
              <div className="mt-1 text-xs text-slate-500 tabular-nums">{formatMicroQuota(redisAvail)}</div>
            </div>

            <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
              <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
                <span>Redis 流式预冻结中</span>
                <span className="rounded bg-amber-50 px-1.5 py-0.5 text-[10px] font-medium text-amber-700 dark:bg-amber-500/15 dark:text-amber-300">
                  两阶段 Reserve
                </span>
              </div>
              <div className="mt-2 text-2xl font-semibold text-amber-600 tabular-nums dark:text-amber-300">
                {formatMicroQuota(redisFrozen)}
              </div>
              <div className="mt-1 text-xs text-slate-500 tabular-nums">
                {formatUSD(redisFrozen)} 冻结于活跃 SSE 流中
              </div>
            </div>

            <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
              <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
                <span>数据库已结算账本</span>
                <span className="text-xs text-slate-500 dark:text-slate-400 tabular-nums">已消耗 {usedPct.toFixed(2)}%</span>
              </div>
              <div className="mt-2 text-xl font-semibold text-emerald-600 tabular-nums dark:text-emerald-300">
                {formatUSD(activeTenant.used_quota)} / {formatUSD(activeTenant.total_quota)}
              </div>
              <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-slate-200 dark:bg-slate-800">
                <div className="h-full bg-emerald-500" style={{ width: `${usedPct}%` }} />
              </div>
            </div>

            <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
              <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
                <span>周期预算管控（自动清零）</span>
                <span
                  className={`rounded px-1.5 py-0.5 text-[10px] font-medium ${
                    tenantBudgetEnabled ? "bg-cyan-50 text-cyan-700 dark:bg-cyan-500/15 dark:text-cyan-300" : "bg-slate-100 text-slate-500 dark:bg-slate-800 dark:text-slate-400"
                  }`}
                >
                  {budgetPeriodLabel(activeTenant.budget_period)}
                </span>
              </div>
              {tenantBudgetEnabled ? (
                <>
                  <div className="mt-2 text-xl font-semibold text-cyan-700 tabular-nums dark:text-cyan-200">
                    {formatUSD(tenantBudgetUsed)} / {formatUSD(activeTenant.budget_limit_quota)}
                  </div>
                  <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-slate-200 dark:bg-slate-800">
                    <div
                      className={`h-full transition-all ${
                        tenantBudgetPct >= 95
                          ? "bg-rose-500"
                          : tenantBudgetPct >= 80
                            ? "bg-amber-500 dark:bg-amber-400"
                            : "bg-cyan-500 dark:bg-cyan-400"
                      }`}
                      style={{ width: `${tenantBudgetPct}%` }}
                    />
                  </div>
                  <div className="mt-1.5 flex items-center justify-between text-[11px] text-slate-500 tabular-nums">
                    <span>占周期上限 {tenantBudgetPct.toFixed(1)}%</span>
                    <span>
                      下次清零：{activeTenant.budget_reset_at ? formatDateTime(activeTenant.budget_reset_at) : "-"}
                    </span>
                  </div>
                </>
              ) : (
                <>
                  <div className="mt-2 text-sm font-medium text-slate-500 dark:text-slate-400">仅受总授信余额约束</div>
                  <button
                    type="button"
                    onClick={openEditTenantModal}
                    className="mt-2 inline-flex items-center gap-1 text-xs font-medium text-indigo-600 hover:text-indigo-500 dark:text-indigo-300 dark:hover:text-indigo-200"
                  >
                    <CalendarClock className="h-3.5 w-3.5" />
                    立即开启日/月自动预算重置 →
                  </button>
                </>
              )}
            </div>
          </div>
        )}

        {revealedKey && (
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-emerald-200 bg-emerald-50 px-4 py-3 text-xs dark:border-emerald-500/40 dark:bg-emerald-500/10">
            <div>
              <div className="font-semibold text-emerald-800 dark:text-emerald-200">
                API 密钥明文（已通过 AES-256-GCM 安全托管，可随时在下方列表查看或复制）：
              </div>
              <code className="mt-1 block font-mono text-sm text-slate-900 dark:text-white">{revealedKey}</code>
            </div>
            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={() => {
                  void copyToClipboard(revealedKey).then((ok) => {
                    if (ok) {
                      setCopied(true);
                      setTimeout(() => setCopied(false), 1500);
                    }
                  });
                }}
                className="inline-flex items-center gap-1 rounded-lg border border-emerald-300 bg-white px-3 py-1.5 text-emerald-700 hover:bg-emerald-100/60 dark:border-emerald-400/30 dark:bg-slate-900 dark:text-emerald-200 dark:hover:bg-slate-800"
              >
                {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                {copied ? "已复制" : "复制密钥"}
              </button>
              <button
                type="button"
                onClick={() => {
                  setSavedPlaygroundKey(revealedKey);
                  router.push("/playground");
                }}
                className="inline-flex items-center gap-1 rounded-lg bg-indigo-600 px-3 py-1.5 font-semibold text-white hover:bg-indigo-500"
              >
                <TerminalSquare className="h-3.5 w-3.5" />
                带入演练场测试
              </button>
            </div>
          </div>
        )}

        {/* API Keys Section */}
        <div className="rounded-xl border border-slate-200 bg-white shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
          <div className="flex items-center justify-between border-b border-slate-200 px-4 py-3 dark:border-slate-800/80">
            <div className="flex items-center gap-2 text-sm font-semibold text-slate-900 dark:text-white">
              <KeyRound className="h-4 w-4 text-indigo-600 dark:text-indigo-400" />
              客户端 API 密钥
            </div>
            <button
              type="button"
              onClick={() => setShowNewKey(true)}
              className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3 py-1.5 text-xs font-semibold text-white hover:bg-indigo-500"
            >
              <Plus className="h-3.5 w-3.5" />
              签发 API 密钥
            </button>
          </div>
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-slate-200 bg-slate-50/70 text-slate-500 dark:border-slate-800/80 dark:bg-transparent dark:text-slate-400">
                <tr>
                  <th className="px-4 py-2.5 font-medium">名称 / 前缀</th>
                  <th className="px-4 py-2.5 font-medium">状态</th>
                  <th className="px-4 py-2.5 font-medium">限流阈值 (RPM / TPM / 并发)</th>
                  <th className="px-4 py-2.5 font-medium">总配额消耗</th>
                  <th className="px-4 py-2.5 font-medium">周期预算 (自动清零)</th>
                  <th className="px-4 py-2.5 text-right font-medium">操作</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-200 tabular-nums dark:divide-slate-800/60">
                {keys.length === 0 ? (
                  <tr>
                    <td colSpan={6} className="px-4 py-8 text-center text-slate-500">
                      当前租户暂未签发任何 API 密钥。
                    </td>
                  </tr>
                ) : (
                  keys.map((k) => {
                    const kbEnabled = (k.budget_period === "daily" || k.budget_period === "monthly") && k.budget_limit_quota > 0;
                    const kbUsed = (k.runtime_budget_used ?? k.budget_used_quota ?? 0) + (k.runtime_budget_frozen ?? 0);
                    const kbPct = kbEnabled ? Math.min(100, (kbUsed / k.budget_limit_quota) * 100) : 0;
                    const isExpired = Boolean(k.expires_at && new Date(k.expires_at).getTime() <= Date.now());
                    const whitelist = k.allowed_models || [];
                    return (
                      <tr key={k.id} className="hover:bg-slate-50 dark:hover:bg-slate-800/30">
                        <td className="px-4 py-2.5">
                          <div className="font-medium text-slate-900 dark:text-white">{k.name}</div>
                          {revealedMap[k.id] ? (
                            <code className="mt-0.5 inline-block rounded bg-indigo-50 px-1.5 py-0.5 font-mono text-[11px] text-indigo-800 ring-1 ring-indigo-200 dark:bg-indigo-500/15 dark:text-indigo-200 dark:ring-indigo-500/30">
                              {revealedMap[k.id]}
                            </code>
                          ) : (
                            <div className="flex items-center gap-1.5 font-mono text-[11px] text-slate-500 dark:text-slate-400">
                              <span>{k.key_prefix}••••••••</span>
                              {!k.can_reveal && (
                                <span className="rounded bg-amber-50 px-1.5 py-0.2 font-sans text-[10px] text-amber-700 dark:bg-amber-500/15 dark:text-amber-300">
                                  历史仅哈希
                                </span>
                              )}
                            </div>
                          )}
                          <div className="mt-1 flex flex-wrap items-center gap-1 text-[10px]">
                            {whitelist.length === 0 ? (
                              <span className="rounded border border-slate-200 bg-slate-50 px-1.5 py-0.2 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300">
                                全部模型
                              </span>
                            ) : (
                              <span
                                title={whitelist.join(", ")}
                                className="rounded border border-indigo-200 bg-indigo-50 px-1.5 py-0.2 font-mono text-indigo-700 dark:border-indigo-500/30 dark:bg-indigo-500/15 dark:text-indigo-300"
                              >
                                限 {whitelist.length} 模型: {whitelist.slice(0, 2).join(", ")}
                                {whitelist.length > 2 ? ` +${whitelist.length - 2}` : ""}
                              </span>
                            )}
                            {k.expires_at ? (
                              <span
                                className={`inline-flex items-center gap-0.5 rounded px-1.5 py-0.2 ${
                                  isExpired
                                    ? "border border-rose-200 bg-rose-50 font-medium text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/15 dark:text-rose-300"
                                    : "border border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-500/30 dark:bg-amber-500/15 dark:text-amber-300"
                                }`}
                              >
                                <Clock className="h-2.5 w-2.5" />
                                {isExpired ? "已过期" : `至 ${formatDateTime(k.expires_at)}`}
                              </span>
                            ) : (
                              <span className="text-slate-400 dark:text-slate-500">永不过期</span>
                            )}
                          </div>
                        </td>
                        <td className="px-4 py-2.5">
                          <span
                            className={`rounded px-2 py-0.5 font-medium ${
                              k.status === 1
                                ? "bg-emerald-50 text-emerald-700 ring-1 ring-emerald-200 dark:bg-emerald-500/15 dark:text-emerald-300 dark:ring-0"
                                : "bg-rose-50 text-rose-700 ring-1 ring-rose-200 dark:bg-rose-500/15 dark:text-rose-300 dark:ring-0"
                            }`}
                          >
                            {k.status === 1 ? "启用" : "停用"}
                          </span>
                        </td>
                        <td className="px-4 py-2.5 text-slate-700 dark:text-slate-300">
                          {formatNumber(k.rpm_limit)} / {formatNumber(k.tpm_limit)} / {k.max_inflight}
                        </td>
                        <td className="px-4 py-2.5 text-slate-700 dark:text-slate-300">
                          {formatMicroQuota(k.used_quota)} /{" "}
                          {k.quota_limit < 0 ? "共享租户池" : formatMicroQuota(k.quota_limit)}
                        </td>
                        <td className="px-4 py-2.5">
                          {kbEnabled ? (
                            <div className="min-w-[160px]">
                              <div className="flex items-center justify-between text-[11px] text-cyan-700 dark:text-cyan-200">
                                <span>{budgetPeriodLabel(k.budget_period)}</span>
                                <span>
                                  {formatUSD(kbUsed)} / {formatUSD(k.budget_limit_quota)}
                                </span>
                              </div>
                              <div className="mt-1 h-1 w-full overflow-hidden rounded-full bg-slate-200 dark:bg-slate-800">
                                <div
                                  className={`h-full ${kbPct >= 90 ? "bg-rose-500" : "bg-cyan-500 dark:bg-cyan-400"}`}
                                  style={{ width: `${kbPct}%` }}
                                />
                              </div>
                            </div>
                          ) : (
                            <span className="text-slate-400 dark:text-slate-500">无限制</span>
                          )}
                        </td>
                        <td className="px-4 py-2.5 text-right">
                          <div className="inline-flex flex-wrap items-center justify-end gap-1.5">
                            {k.can_reveal && (
                              <>
                                <button
                                  type="button"
                                  disabled={busyKeyId === k.id}
                                  onClick={() => void handleCopyAPIKey(k)}
                                  title="复制完整 API 密钥"
                                  className="inline-flex items-center gap-1 rounded border border-emerald-200 bg-emerald-50 px-2 py-1 text-[11px] font-medium text-emerald-700 hover:bg-emerald-100 disabled:opacity-50 dark:border-emerald-500/30 dark:bg-emerald-500/15 dark:text-emerald-300 dark:hover:bg-emerald-500/25"
                                >
                                  {copiedKeyId === k.id ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />}
                                  {copiedKeyId === k.id ? "已复制" : "复制"}
                                </button>
                                <button
                                  type="button"
                                  disabled={busyKeyId === k.id}
                                  onClick={() => void handleToggleRevealAPIKey(k)}
                                  title={revealedMap[k.id] ? "隐藏明文" : "查看完整密钥"}
                                  className="inline-flex items-center gap-1 rounded border border-slate-200 bg-white px-2 py-1 text-[11px] text-slate-700 hover:bg-slate-100 disabled:opacity-50 dark:border-slate-700 dark:bg-slate-800/80 dark:text-slate-200 dark:hover:bg-slate-700"
                                >
                                  {revealedMap[k.id] ? <EyeOff className="h-3 w-3" /> : <Eye className="h-3 w-3" />}
                                  {revealedMap[k.id] ? "隐藏" : "查看"}
                                </button>
                                <button
                                  type="button"
                                  disabled={busyKeyId === k.id}
                                  onClick={() => void handleLoadPlaygroundWithKey(k)}
                                  title="带入流式演练场测试"
                                  className="inline-flex items-center gap-1 rounded border border-indigo-200 bg-indigo-50 px-2 py-1 text-[11px] text-indigo-700 hover:bg-indigo-100 disabled:opacity-50 dark:border-indigo-500/30 dark:bg-indigo-500/15 dark:text-indigo-300 dark:hover:bg-indigo-500/25"
                                >
                                  <TerminalSquare className="h-3 w-3" />
                                  演练场
                                </button>
                              </>
                            )}
                            <button
                              type="button"
                              disabled={busyKeyId === k.id}
                              onClick={() => void handleRotateAPIKey(k)}
                              title="签发新密钥替代旧密钥并立即复制到剪贴板"
                              className="inline-flex items-center gap-1 rounded border border-amber-200 bg-amber-50 px-2 py-1 text-[11px] font-medium text-amber-700 hover:bg-amber-100 disabled:opacity-50 dark:border-amber-500/30 dark:bg-amber-500/15 dark:text-amber-300 dark:hover:bg-amber-500/25"
                            >
                              <RotateCcw className="h-3 w-3" />
                              {k.can_reveal ? "轮换" : "重置并复制"}
                            </button>
                            <button
                              type="button"
                              disabled={accessCheckingId === k.id}
                              onClick={() => void handleTestKeyAccess(k)}
                              title="实时模拟检测该密钥对当前模型目录的放行权限与有效期状态"
                              className="inline-flex items-center gap-1 rounded border border-sky-200 bg-sky-50 px-2 py-1 text-[11px] font-medium text-sky-700 hover:bg-sky-100 disabled:opacity-50 dark:border-sky-500/30 dark:bg-sky-500/15 dark:text-sky-300 dark:hover:bg-sky-500/25"
                            >
                              <ShieldCheck className="h-3 w-3" />
                              {accessCheckingId === k.id ? "验权中" : "验权"}
                            </button>
                            <button
                              type="button"
                              onClick={() => openEditKeyModal(k)}
                              className="inline-flex items-center gap-1 rounded border border-indigo-200 bg-indigo-50 px-2 py-1 text-[11px] text-indigo-700 hover:bg-indigo-100 dark:border-indigo-500/30 dark:bg-transparent dark:text-indigo-300 dark:hover:bg-indigo-500/15"
                            >
                              <SlidersHorizontal className="h-3 w-3" />
                              权限/预算
                            </button>
                            <button
                              type="button"
                              onClick={async () => {
                                await updateAPIKey(k.id, { status: k.status === 1 ? 2 : 1 });
                                await loadAll();
                              }}
                              className="rounded border border-slate-200 px-2 py-1 text-[11px] text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                            >
                              {k.status === 1 ? "停用" : "启用"}
                            </button>
                            <button
                              type="button"
                              onClick={async () => {
                                await deleteAPIKey(k.id);
                                await loadAll();
                              }}
                              className="rounded border border-rose-200 p-1 text-rose-600 hover:bg-rose-50 dark:border-rose-500/30 dark:text-rose-300 dark:hover:bg-rose-500/15"
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          </div>
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>
        </div>

        {/* Ledger vs Audit Logs Tabs */}
        <div className="rounded-xl border border-slate-200 bg-white shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
          <div className="flex items-center gap-2 border-b border-slate-200 px-4 py-2.5 dark:border-slate-800/80">
            <button
              type="button"
              onClick={() => setTab("ledger")}
              className={`rounded-lg px-3 py-1.5 text-xs font-medium ${
                tab === "ledger" ? "bg-indigo-50 text-indigo-700 dark:bg-indigo-500/20 dark:text-indigo-300" : "text-slate-600 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-200"
              }`}
            >
              不可变资金流水 ({ledger.length})
            </button>
            <button
              type="button"
              onClick={() => setTab("logs")}
              className={`rounded-lg px-3 py-1.5 text-xs font-medium ${
                tab === "logs" ? "bg-indigo-50 text-indigo-700 dark:bg-indigo-500/20 dark:text-indigo-300" : "text-slate-600 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-200"
              }`}
            >
              租户请求审计 ({logs.length})
            </button>
          </div>

          <div className="overflow-x-auto">
            {tab === "ledger" ? (
              <table className="w-full text-left text-xs">
                <thead className="border-b border-slate-200 bg-slate-50/70 text-slate-500 dark:border-slate-800/80 dark:bg-transparent dark:text-slate-400">
                  <tr>
                    <th className="px-4 py-2.5 font-medium">时间</th>
                    <th className="px-4 py-2.5 font-medium">请求 / 关联单号</th>
                    <th className="px-4 py-2.5 font-medium">流水类型</th>
                    <th className="px-4 py-2.5 font-medium">Token (输入/输出)</th>
                    <th className="px-4 py-2.5 text-right font-medium">额度变动</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-200 tabular-nums dark:divide-slate-800/60">
                  {ledger.map((e) => (
                    <tr key={`${e.id}-${e.request_id}`} className="hover:bg-slate-50 dark:hover:bg-slate-800/30">
                      <td className="px-4 py-2.5 text-slate-500 dark:text-slate-400">{formatTime(e.created_at)}</td>
                      <td className="px-4 py-2.5 font-mono text-[11px] text-slate-700 dark:text-slate-300">{e.request_id}</td>
                      <td className="px-4 py-2.5">
                        <span
                          className={`rounded px-1.5 py-0.5 font-medium ${
                            e.event_type === 2
                              ? "bg-emerald-50 text-emerald-700 ring-1 ring-emerald-200 dark:bg-emerald-500/15 dark:text-emerald-300 dark:ring-0"
                              : e.event_type === 1
                                ? "bg-slate-100 text-slate-700 dark:bg-slate-700/50 dark:text-slate-200"
                                : "bg-amber-50 text-amber-700 ring-1 ring-amber-200 dark:bg-amber-500/15 dark:text-amber-300 dark:ring-0"
                          }`}
                        >
                          {e.event_type === 2 ? "管理员充值" : e.event_type === 1 ? "消费结算" : "对账冲正"}
                        </span>
                      </td>
                      <td className="px-4 py-2.5 text-slate-700 dark:text-slate-300">
                        {e.prompt_tokens} / {e.completion_tokens}
                      </td>
                      <td
                        className={`px-4 py-2.5 text-right font-semibold ${
                          e.delta_quota >= 0 ? "text-emerald-600 dark:text-emerald-300" : "text-rose-600 dark:text-rose-300"
                        }`}
                      >
                        {e.delta_quota >= 0 ? "+" : ""}
                        {formatMicroQuota(e.delta_quota)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            ) : (
              <table className="w-full text-left text-xs">
                <thead className="border-b border-slate-200 bg-slate-50/70 text-slate-500 dark:border-slate-800/80 dark:bg-transparent dark:text-slate-400">
                  <tr>
                    <th className="px-4 py-2.5 font-medium">时间</th>
                    <th className="px-4 py-2.5 font-medium">模型</th>
                    <th className="px-4 py-2.5 font-medium">预冻 → 实扣</th>
                    <th className="px-4 py-2.5 font-medium">TTFT</th>
                    <th className="px-4 py-2.5 font-medium">完成状态</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-200 tabular-nums dark:divide-slate-800/60">
                  {logs.map((row) => (
                    <tr key={row.request_id} className="hover:bg-slate-50 dark:hover:bg-slate-800/30">
                      <td className="px-4 py-2.5 text-slate-500 dark:text-slate-400">{formatTime(row.created_at)}</td>
                      <td className="px-4 py-2.5 font-medium text-slate-800 dark:text-slate-200">{row.requested_model}</td>
                      <td className="px-4 py-2.5 text-slate-700 dark:text-slate-300">
                        {formatMicroQuota(row.reserved_quota)} → {formatMicroQuota(row.cost_quota)}
                      </td>
                      <td className="px-4 py-2.5 text-slate-700 dark:text-slate-300">{row.ttft_ms} ms</td>
                      <td className="px-4 py-2.5 text-slate-800 dark:text-slate-200">
                        {row.status_code} · {row.finish_status}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
        </div>
      </div>

      {/* Create Tenant Modal */}
      {showNewTenant && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 px-4 backdrop-blur-xs dark:bg-black/70">
          <div className="w-full max-w-md rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-700 dark:bg-[#0f1624]">
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-base font-semibold text-slate-900 dark:text-white">新建企业租户工作空间</h2>
              <button type="button" onClick={() => setShowNewTenant(false)} className="text-slate-400 hover:text-slate-700 dark:hover:text-white">
                <X className="h-5 w-5" />
              </button>
            </div>
            <form onSubmit={handleCreateTenant} className="space-y-3 text-xs">
              <div>
                <label className="mb-1 block text-slate-700 dark:text-slate-300">工作空间名称</label>
                <input required value={tenantName} onChange={(e) => setTenantName(e.target.value)} className={inputCls} />
              </div>
              <div className="grid grid-cols-2 gap-2">
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">路由等级分组</label>
                  <select value={tenantTier} onChange={(e) => setTenantTier(e.target.value)} className={inputCls}>
                    <option value="default">default（默认）</option>
                    <option value="vip">vip（9折）</option>
                    <option value="enterprise">enterprise（8折）</option>
                  </select>
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">初始授信总额 (USD)</label>
                  <input type="number" step="0.1" value={tenantUSD} onChange={(e) => setTenantUSD(Number(e.target.value))} className={inputCls} />
                </div>
              </div>
              <div className="grid grid-cols-2 gap-2">
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">周期预算重置</label>
                  <select
                    value={tenantBudgetPeriod}
                    onChange={(e) => setTenantBudgetPeriod(e.target.value as "none" | "daily" | "monthly")}
                    className={inputCls}
                  >
                    <option value="none">不限周期</option>
                    <option value="daily">每日自动清零 (UTC)</option>
                    <option value="monthly">每月自动清零 (UTC)</option>
                  </select>
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">单周期预算上限 (USD)</label>
                  <input
                    type="number"
                    step="0.1"
                    disabled={tenantBudgetPeriod === "none"}
                    value={tenantBudgetUSD}
                    onChange={(e) => setTenantBudgetUSD(Number(e.target.value))}
                    className={inputCls}
                  />
                </div>
              </div>
              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setShowNewTenant(false)}
                  className="rounded-lg border border-slate-200 px-4 py-2 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                >
                  取消
                </button>
                <button type="submit" className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500">
                  创 建
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Edit Active Tenant Periodic Budget & Rate Limits Modal */}
      {showEditTenantBudget && activeTenant && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 px-4 backdrop-blur-xs dark:bg-black/70">
          <div className="w-full max-w-md rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-700 dark:bg-[#0f1624]">
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-base font-semibold text-slate-900 dark:text-white">配置「{activeTenant.name}」预算与限流</h2>
              <button type="button" onClick={() => setShowEditTenantBudget(false)} className="text-slate-400 hover:text-slate-700 dark:hover:text-white">
                <X className="h-5 w-5" />
              </button>
            </div>
            <form onSubmit={handleUpdateTenantBudget} className="space-y-3 text-xs">
              <div className="grid grid-cols-2 gap-2">
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">自动清零周期</label>
                  <select
                    value={editTenantPeriod}
                    onChange={(e) => setEditTenantPeriod(e.target.value as "none" | "daily" | "monthly")}
                    className={inputCls}
                  >
                    <option value="none">不启用周期上限</option>
                    <option value="daily">每日零点自动清零 (UTC)</option>
                    <option value="monthly">每月1日自动清零 (UTC)</option>
                  </select>
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">单周期上限 (USD)</label>
                  <input
                    type="number"
                    step="0.01"
                    disabled={editTenantPeriod === "none"}
                    value={editTenantBudgetUSD}
                    onChange={(e) => setEditTenantBudgetUSD(Number(e.target.value))}
                    className={inputCls}
                  />
                </div>
              </div>
              {editTenantPeriod !== "none" && (
                <div className="rounded-lg border border-cyan-200 bg-cyan-50 px-3 py-2 text-[11px] text-cyan-800 dark:border-cyan-500/20 dark:bg-cyan-500/5 dark:text-cyan-200">
                  折合 {formatMicroQuota(editTenantBudgetUSD * MICRO_QUOTA_PER_USD)}；Lua 预扣将在窗口翻篇时零开销自动清零。
                </div>
              )}
              <div className="grid grid-cols-3 gap-2">
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">租户 RPM</label>
                  <input type="number" value={editTenantRPM} onChange={(e) => setEditTenantRPM(Number(e.target.value))} className={inputCls} />
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">租户 TPM</label>
                  <input type="number" value={editTenantTPM} onChange={(e) => setEditTenantTPM(Number(e.target.value))} className={inputCls} />
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">最大并发流</label>
                  <input type="number" value={editTenantInf} onChange={(e) => setEditTenantInf(Number(e.target.value))} className={inputCls} />
                </div>
              </div>
              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setShowEditTenantBudget(false)}
                  className="rounded-lg border border-slate-200 px-4 py-2 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                >
                  取消
                </button>
                <button type="submit" className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500">
                  保存并热同步
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Grant Quota Modal */}
      {showGrant && activeTenant && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 px-4 backdrop-blur-xs dark:bg-black/70">
          <div className="w-full max-w-md rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-700 dark:bg-[#0f1624]">
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-base font-semibold text-slate-900 dark:text-white">为「{activeTenant.name}」授信充值</h2>
              <button type="button" onClick={() => setShowGrant(false)} className="text-slate-400 hover:text-slate-700 dark:hover:text-white">
                <X className="h-5 w-5" />
              </button>
            </div>
            <form onSubmit={handleGrantQuota} className="space-y-3 text-xs">
              <div className="flex gap-2">
                {[5, 25, 100].map((v) => (
                  <button
                    key={v}
                    type="button"
                    onClick={() => setGrantUSD(v)}
                    className="rounded border border-slate-200 bg-slate-100 px-3 py-1.5 font-medium text-slate-700 hover:bg-slate-200 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200 dark:hover:bg-slate-700"
                  >
                    +${v}
                  </button>
                ))}
              </div>
              <div>
                <label className="mb-1 block text-slate-700 dark:text-slate-300">
                  充值金额 (USD)（约合 {formatMicroQuota(grantUSD * MICRO_QUOTA_PER_USD)}）
                </label>
                <input type="number" step="0.01" value={grantUSD} onChange={(e) => setGrantUSD(Number(e.target.value))} className={inputCls} />
              </div>
              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setShowGrant(false)}
                  className="rounded-lg border border-slate-200 px-4 py-2 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                >
                  取消
                </button>
                <button type="submit" className="rounded-lg bg-emerald-600 px-4 py-2 font-semibold text-white hover:bg-emerald-500">
                  确认入账
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Create API Key Modal */}
      {showNewKey && activeTenant && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 px-4 backdrop-blur-xs dark:bg-black/70">
          <div className="w-full max-w-md rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-700 dark:bg-[#0f1624]">
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-base font-semibold text-slate-900 dark:text-white">为「{activeTenant.name}」签发密钥</h2>
              <button type="button" onClick={() => setShowNewKey(false)} className="text-slate-400 hover:text-slate-700 dark:hover:text-white">
                <X className="h-5 w-5" />
              </button>
            </div>
            <form onSubmit={handleCreateKey} className="space-y-3 text-xs">
              <div>
                <label className="mb-1 block text-slate-700 dark:text-slate-300">密钥备注名</label>
                <input required value={keyName} onChange={(e) => setKeyName(e.target.value)} className={inputCls} />
              </div>
              <div className="grid grid-cols-3 gap-2">
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">每分钟请求 (RPM)</label>
                  <input type="number" value={keyRPM} onChange={(e) => setKeyRPM(Number(e.target.value))} className={inputCls} />
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">每分钟 Token (TPM)</label>
                  <input type="number" value={keyTPM} onChange={(e) => setKeyTPM(Number(e.target.value))} className={inputCls} />
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">最大并发数</label>
                  <input type="number" value={keyMaxInf} onChange={(e) => setKeyMaxInf(Number(e.target.value))} className={inputCls} />
                </div>
              </div>
              <div>
                <label className="mb-1 block text-slate-700 dark:text-slate-300">总配额上限（micro_quota，-1 表示共享租户池）</label>
                <input type="number" value={keyCap} onChange={(e) => setKeyCap(Number(e.target.value))} className={inputCls} />
              </div>
              <div className="grid grid-cols-2 gap-2">
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">密钥周期预算</label>
                  <select
                    value={keyBudgetPeriod}
                    onChange={(e) => setKeyBudgetPeriod(e.target.value as "none" | "daily" | "monthly")}
                    className={inputCls}
                  >
                    <option value="none">不限周期</option>
                    <option value="daily">每日自动清零</option>
                    <option value="monthly">每月自动清零</option>
                  </select>
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">单周期上限 (USD)</label>
                  <input
                    type="number"
                    step="0.01"
                    disabled={keyBudgetPeriod === "none"}
                    value={keyBudgetUSD}
                    onChange={(e) => setKeyBudgetUSD(Number(e.target.value))}
                    className={inputCls}
                  />
                </div>
              </div>
              <KeyScopeAndExpiryFields
                catalogModels={catalogModels}
                selectedModels={keyAllowedModels}
                onChangeSelectedModels={setKeyAllowedModels}
                customModelsText={keyCustomModels}
                onChangeCustomModelsText={setKeyCustomModels}
                expiresLocal={keyExpiresLocal}
                onChangeExpiresLocal={setKeyExpiresLocal}
                inputCls={inputCls}
              />
              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setShowNewKey(false)}
                  className="rounded-lg border border-slate-200 px-4 py-2 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                >
                  取消
                </button>
                <button type="submit" className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500">
                  生成密钥
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Edit API Key Budget, Whitelist & Expiry Modal */}
      {editingKey && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 px-4 backdrop-blur-xs dark:bg-black/70">
          <div className="max-h-[92vh] w-full max-w-lg overflow-y-auto rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-700 dark:bg-[#0f1624]">
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-base font-semibold text-slate-900 dark:text-white">编辑密钥「{editingKey.name}」权限与预算</h2>
              <button type="button" onClick={() => setEditingKey(null)} className="text-slate-400 hover:text-slate-700 dark:hover:text-white">
                <X className="h-5 w-5" />
              </button>
            </div>
            <form onSubmit={handleUpdateKeyBudget} className="space-y-3 text-xs">
              <div className="grid grid-cols-2 gap-2">
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">密钥周期预算</label>
                  <select
                    value={editKeyPeriod}
                    onChange={(e) => setEditKeyPeriod(e.target.value as "none" | "daily" | "monthly")}
                    className={inputCls}
                  >
                    <option value="none">不限周期</option>
                    <option value="daily">每日自动清零</option>
                    <option value="monthly">每月自动清零</option>
                  </select>
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">单周期上限 (USD)</label>
                  <input
                    type="number"
                    step="0.01"
                    disabled={editKeyPeriod === "none"}
                    value={editKeyBudgetUSD}
                    onChange={(e) => setEditKeyBudgetUSD(Number(e.target.value))}
                    className={inputCls}
                  />
                </div>
              </div>
              <div>
                <label className="mb-1 block text-slate-700 dark:text-slate-300">总配额上限（micro_quota，-1 表示共享租户池）</label>
                <input type="number" value={editKeyCap} onChange={(e) => setEditKeyCap(Number(e.target.value))} className={inputCls} />
              </div>
              <div className="grid grid-cols-3 gap-2">
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">RPM</label>
                  <input type="number" value={editKeyRPM} onChange={(e) => setEditKeyRPM(Number(e.target.value))} className={inputCls} />
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">TPM</label>
                  <input type="number" value={editKeyTPM} onChange={(e) => setEditKeyTPM(Number(e.target.value))} className={inputCls} />
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">并发上限</label>
                  <input type="number" value={editKeyInf} onChange={(e) => setEditKeyInf(Number(e.target.value))} className={inputCls} />
                </div>
              </div>
              <KeyScopeAndExpiryFields
                catalogModels={catalogModels}
                selectedModels={editKeyAllowedModels}
                onChangeSelectedModels={setEditKeyAllowedModels}
                customModelsText={editKeyCustomModels}
                onChangeCustomModelsText={setEditKeyCustomModels}
                expiresLocal={editKeyExpiresLocal}
                onChangeExpiresLocal={setEditKeyExpiresLocal}
                inputCls={inputCls}
              />
              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setEditingKey(null)}
                  className="rounded-lg border border-slate-200 px-4 py-2 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                >
                  取消
                </button>
                <button type="submit" className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500">
                  保存生效
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* API Key Live Access Check Result Modal */}
      {accessCheckResult && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 px-4 backdrop-blur-xs dark:bg-black/70">
          <div className="w-full max-w-lg rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-700 dark:bg-[#0f1624]">
            <div className="mb-4 flex items-center justify-between">
              <div className="flex items-center gap-2">
                <ShieldCheck className={`h-5 w-5 ${accessCheckResult.active ? "text-emerald-600 dark:text-emerald-400" : "text-rose-600 dark:text-rose-400"}`} />
                <h2 className="text-base font-semibold text-slate-900 dark:text-white">
                  密钥实时验权：「{accessCheckResult.name}」
                </h2>
              </div>
              <button type="button" onClick={() => setAccessCheckResult(null)} className="text-slate-400 hover:text-slate-700 dark:hover:text-white">
                <X className="h-5 w-5" />
              </button>
            </div>

            <div className="space-y-3 text-xs">
              <div
                className={`rounded-xl border px-3.5 py-2.5 ${
                  accessCheckResult.active
                    ? "border-emerald-200 bg-emerald-50 text-emerald-800 dark:border-emerald-500/30 dark:bg-emerald-950/30 dark:text-emerald-200"
                    : "border-rose-200 bg-rose-50 text-rose-800 dark:border-rose-500/30 dark:bg-rose-950/30 dark:text-rose-200"
                }`}
              >
                <div className="font-semibold">{accessCheckResult.active ? "验证通过 · 允许路由" : "访问受阻"}</div>
                <div className="mt-1">{accessCheckResult.message}</div>
              </div>

              <div className="grid grid-cols-3 gap-2 rounded-xl border border-slate-200 bg-slate-50 p-3 dark:border-slate-800 dark:bg-[#090d16]">
                <div>
                  <div className="text-[11px] text-slate-500 dark:text-slate-400">所属分组</div>
                  <div className="mt-0.5 font-mono font-semibold text-slate-900 dark:text-white">{accessCheckResult.tier_group}</div>
                </div>
                <div>
                  <div className="text-[11px] text-slate-500 dark:text-slate-400">有效期状态</div>
                  <div className="mt-0.5 font-semibold text-slate-900 dark:text-white">
                    {accessCheckResult.expired
                      ? "已过期"
                      : accessCheckResult.expires_at
                        ? formatDateTime(accessCheckResult.expires_at)
                        : "永不过期"}
                  </div>
                </div>
                <div>
                  <div className="text-[11px] text-slate-500 dark:text-slate-400">白名单模式</div>
                  <div className="mt-0.5 font-semibold text-slate-900 dark:text-white">
                    {accessCheckResult.allowed_models && accessCheckResult.allowed_models.length > 0
                      ? `限 ${accessCheckResult.allowed_models.length} 模型`
                      : "不限全通"}
                  </div>
                </div>
              </div>

              <div>
                <div className="mb-1.5 font-medium text-slate-700 dark:text-slate-300">
                  实际可调用在线模型 ({accessCheckResult.accessible_models.length})
                </div>
                {accessCheckResult.accessible_models.length === 0 ? (
                  <p className="text-slate-400 dark:text-slate-500">当前无放行模型</p>
                ) : (
                  <div className="flex flex-wrap gap-1.5">
                    {accessCheckResult.accessible_models.map((m) => (
                      <span
                        key={m}
                        className="rounded border border-emerald-200 bg-emerald-50 px-2 py-0.5 font-mono text-[11px] text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-500/15 dark:text-emerald-300"
                      >
                        {m}
                      </span>
                    ))}
                  </div>
                )}
              </div>

              {accessCheckResult.blocked_models.length > 0 && (
                <div>
                  <div className="mb-1.5 font-medium text-slate-700 dark:text-slate-300">
                    被白名单拦截的分组模型 ({accessCheckResult.blocked_models.length})
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    {accessCheckResult.blocked_models.map((m) => (
                      <span
                        key={m}
                        className="rounded border border-rose-200 bg-rose-50 px-2 py-0.5 font-mono text-[11px] text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/15 dark:text-rose-300"
                      >
                        {m}
                      </span>
                    ))}
                  </div>
                </div>
              )}

              <div className="flex justify-end pt-2">
                <button
                  type="button"
                  onClick={() => setAccessCheckResult(null)}
                  className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500"
                >
                  关闭
                </button>
              </div>
            </div>
          </div>
        </div>
      )}
    </AppShell>
  );
}
