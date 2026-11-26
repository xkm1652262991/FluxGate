"use client";

import { useCallback, useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { Check, Coins, Copy, KeyRound, Plus, TerminalSquare, Trash2, X } from "lucide-react";

import { AppShell } from "@/components/AppShell";
import {
  createAPIKey,
  createTenant,
  deleteAPIKey,
  grantTenantQuota,
  listAPIKeys,
  listLedgerEntries,
  listTenants,
  listUsageLogs,
  setSavedPlaygroundKey,
  updateAPIKey,
} from "@/lib/api";
import {
  MICRO_QUOTA_PER_USD,
  formatMicroQuota,
  formatNumber,
  formatTime,
  formatUSD,
} from "@/lib/format";
import type { APIKey, QuotaLedgerEntry, Tenant, UsageLog } from "@/lib/types";

export default function TenantsPage() {
  const router = useRouter();
  const [tenants, setTenants] = useState<Tenant[]>([]);
  const [selectedTenantId, setSelectedTenantId] = useState<number>(1);
  const [keys, setKeys] = useState<APIKey[]>([]);
  const [ledger, setLedger] = useState<QuotaLedgerEntry[]>([]);
  const [logs, setLogs] = useState<UsageLog[]>([]);
  const [tab, setTab] = useState<"ledger" | "logs">("ledger");

  const [revealedKey, setRevealedKey] = useState<string>("");
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState("");

  // Modals
  const [showNewTenant, setShowNewTenant] = useState(false);
  const [tenantName, setTenantName] = useState("");
  const [tenantTier, setTenantTier] = useState("default");
  const [tenantUSD, setTenantUSD] = useState(20);

  const [showGrant, setShowGrant] = useState(false);
  const [grantUSD, setGrantUSD] = useState(10);

  const [showNewKey, setShowNewKey] = useState(false);
  const [keyName, setKeyName] = useState("app-service-key");
  const [keyRPM, setKeyRPM] = useState(120);
  const [keyTPM, setKeyTPM] = useState(100000);
  const [keyMaxInf, setKeyMaxInf] = useState(20);
  const [keyCap, setKeyCap] = useState(-1);

  const loadAll = useCallback(async () => {
    try {
      const ts = await listTenants();
      setTenants(ts);
      const activeId =
        ts.find((t) => t.id === selectedTenantId)?.id ?? ts[0]?.id ?? 1;
      if (activeId !== selectedTenantId) {
        setSelectedTenantId(activeId);
      }
      const [ks, ld, lg] = await Promise.all([
        listAPIKeys(activeId),
        listLedgerEntries(activeId, 30),
        listUsageLogs({ tenantId: activeId, limit: 30 }),
      ]);
      setKeys(ks);
      setLedger(ld);
      setLogs(lg);
      setError("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load tenant ledger");
    }
  }, [selectedTenantId]);

  useEffect(() => {
    void loadAll();
    const timer = setInterval(() => void loadAll(), 5000);
    return () => clearInterval(timer);
  }, [loadAll]);

  const activeTenant = tenants.find((t) => t.id === selectedTenantId);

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
      });
      setShowNewTenant(false);
      setTenantName("");
      setSelectedTenantId(created.id);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Create tenant failed");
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
      setError(err instanceof Error ? err.message : "Grant quota failed");
    }
  };

  const handleCreateKey = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeTenant) return;
    try {
      const res = await createAPIKey({
        tenant_id: activeTenant.id,
        name: keyName,
        quota_limit: Number(keyCap),
        rpm_limit: Number(keyRPM),
        tpm_limit: Number(keyTPM),
        max_inflight: Number(keyMaxInf),
      });
      setRevealedKey(res.raw_key);
      setSavedPlaygroundKey(res.raw_key);
      setShowNewKey(false);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Create API key failed");
    }
  };

  const dbAvail = activeTenant ? activeTenant.total_quota - activeTenant.used_quota : 0;
  const redisAvail = activeTenant?.runtime_available ?? dbAvail;
  const redisFrozen = activeTenant?.runtime_frozen ?? 0;
  const usedPct =
    activeTenant && activeTenant.total_quota > 0
      ? Math.min(100, (activeTenant.used_quota / activeTenant.total_quota) * 100)
      : 0;

  return (
    <AppShell>
      <div className="space-y-6">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div>
            <h1 className="text-2xl font-semibold tracking-tight text-white">Tenants & Quota Ledger</h1>
            <p className="text-sm text-slate-400">
              Compare live Redis hot balances, in-flight Reserve freezes, and settled immutable DB ledger
            </p>
          </div>
          <div className="flex items-center gap-2">
            <select
              value={selectedTenantId}
              onChange={(e) => setSelectedTenantId(Number(e.target.value))}
              className="rounded-lg border border-slate-700 bg-[#0f1624] px-3 py-2 text-xs font-medium text-white"
            >
              {tenants.map((t) => (
                <option key={t.id} value={t.id}>
                  #{t.id} {t.name} ({t.tier_group})
                </option>
              ))}
            </select>
            <button
              type="button"
              onClick={() => setShowGrant(true)}
              className="inline-flex items-center gap-1.5 rounded-lg border border-emerald-500/40 bg-emerald-500/15 px-3 py-2 text-xs font-semibold text-emerald-200 hover:bg-emerald-500/25"
            >
              <Coins className="h-3.5 w-3.5" />
              Grant Quota
            </button>
            <button
              type="button"
              onClick={() => setShowNewTenant(true)}
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-700 bg-[#0f1624] px-3 py-2 text-xs font-medium text-slate-200 hover:bg-slate-800"
            >
              <Plus className="h-3.5 w-3.5" />
              New Tenant
            </button>
          </div>
        </div>

        {error && (
          <div className="rounded-xl border border-rose-500/30 bg-rose-500/10 px-4 py-3 text-xs text-rose-300">
            {error}
          </div>
        )}

        {/* Three-State Quota Reconciliation Banner */}
        {activeTenant && (
          <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
            <div className="rounded-xl border border-slate-800/80 bg-[#0f1624] p-4">
              <div className="flex items-center justify-between text-xs text-slate-400">
                <span>Redis Hot Available</span>
                <span className="rounded bg-indigo-500/15 px-1.5 py-0.5 text-[10px] text-indigo-300">
                  {activeTenant.runtime_available !== undefined ? "Live Lua Cache" : "Cold (Mirrors DB)"}
                </span>
              </div>
              <div className="mt-2 text-2xl font-semibold text-white tabular-nums">{formatUSD(redisAvail)}</div>
              <div className="mt-1 text-xs text-slate-500 tabular-nums">{formatMicroQuota(redisAvail)}</div>
            </div>

            <div className="rounded-xl border border-slate-800/80 bg-[#0f1624] p-4">
              <div className="flex items-center justify-between text-xs text-slate-400">
                <span>Redis In-Flight Frozen</span>
                <span className="rounded bg-amber-500/15 px-1.5 py-0.5 text-[10px] text-amber-300">
                  2-Phase Reserve
                </span>
              </div>
              <div className="mt-2 text-2xl font-semibold text-amber-300 tabular-nums">
                {formatMicroQuota(redisFrozen)}
              </div>
              <div className="mt-1 text-xs text-slate-500 tabular-nums">
                {formatUSD(redisFrozen)} held across active SSE streams
              </div>
            </div>

            <div className="rounded-xl border border-slate-800/80 bg-[#0f1624] p-4">
              <div className="flex items-center justify-between text-xs text-slate-400">
                <span>Settled DB Ledger</span>
                <span className="text-xs text-slate-400 tabular-nums">{usedPct.toFixed(2)}% used</span>
              </div>
              <div className="mt-2 text-2xl font-semibold text-emerald-300 tabular-nums">
                {formatUSD(activeTenant.used_quota)} / {formatUSD(activeTenant.total_quota)}
              </div>
              <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-slate-800">
                <div className="h-full bg-emerald-500" style={{ width: `${usedPct}%` }} />
              </div>
            </div>
          </div>
        )}

        {revealedKey && (
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-emerald-500/40 bg-emerald-500/10 px-4 py-3 text-xs">
            <div>
              <div className="font-semibold text-emerald-200">
                New API Key Issued (copy now — stored as SHA-256 hash on server):
              </div>
              <code className="mt-1 block font-mono text-sm text-white">{revealedKey}</code>
            </div>
            <div className="flex items-center gap-2">
              <button
                type="button"
                onClick={() => {
                  void navigator.clipboard.writeText(revealedKey);
                  setCopied(true);
                  setTimeout(() => setCopied(false), 1500);
                }}
                className="inline-flex items-center gap-1 rounded-lg border border-emerald-400/30 bg-slate-900 px-3 py-1.5 text-emerald-200 hover:bg-slate-800"
              >
                {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                {copied ? "Copied" : "Copy Key"}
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
                Use in Playground
              </button>
            </div>
          </div>
        )}

        {/* API Keys Section */}
        <div className="rounded-xl border border-slate-800/80 bg-[#0f1624]">
          <div className="flex items-center justify-between border-b border-slate-800/80 px-4 py-3">
            <div className="flex items-center gap-2 text-sm font-semibold text-white">
              <KeyRound className="h-4 w-4 text-indigo-400" />
              API Keys
            </div>
            <button
              type="button"
              onClick={() => setShowNewKey(true)}
              className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3 py-1.5 text-xs font-semibold text-white hover:bg-indigo-500"
            >
              <Plus className="h-3.5 w-3.5" />
              Issue API Key
            </button>
          </div>
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-slate-800/80 text-slate-400">
                <tr>
                  <th className="px-4 py-2.5 font-medium">Name / Prefix</th>
                  <th className="px-4 py-2.5 font-medium">Status</th>
                  <th className="px-4 py-2.5 font-medium">Limits (RPM / TPM / Inflight)</th>
                  <th className="px-4 py-2.5 font-medium">Quota Usage</th>
                  <th className="px-4 py-2.5 text-right font-medium">Actions</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-800/60 tabular-nums">
                {keys.length === 0 ? (
                  <tr>
                    <td colSpan={5} className="px-4 py-8 text-center text-slate-500">
                      No API keys issued for this tenant yet.
                    </td>
                  </tr>
                ) : (
                  keys.map((k) => (
                    <tr key={k.id} className="hover:bg-slate-800/30">
                      <td className="px-4 py-2.5">
                        <div className="font-medium text-white">{k.name}</div>
                        <div className="font-mono text-[11px] text-slate-400">{k.key_prefix}••••••••</div>
                      </td>
                      <td className="px-4 py-2.5">
                        <span
                          className={`rounded px-2 py-0.5 font-medium ${
                            k.status === 1
                              ? "bg-emerald-500/15 text-emerald-300"
                              : "bg-rose-500/15 text-rose-300"
                          }`}
                        >
                          {k.status === 1 ? "Active" : "Disabled"}
                        </span>
                      </td>
                      <td className="px-4 py-2.5 text-slate-300">
                        {formatNumber(k.rpm_limit)} / {formatNumber(k.tpm_limit)} / {k.max_inflight}
                      </td>
                      <td className="px-4 py-2.5 text-slate-300">
                        {formatMicroQuota(k.used_quota)} /{" "}
                        {k.quota_limit < 0 ? "Unlimited (Tenant Pool)" : formatMicroQuota(k.quota_limit)}
                      </td>
                      <td className="px-4 py-2.5 text-right">
                        <div className="inline-flex items-center gap-1.5">
                          <button
                            type="button"
                            onClick={async () => {
                              await updateAPIKey(k.id, { status: k.status === 1 ? 2 : 1 });
                              await loadAll();
                            }}
                            className="rounded border border-slate-700 px-2 py-1 text-[11px] text-slate-300 hover:bg-slate-800"
                          >
                            {k.status === 1 ? "Disable" : "Enable"}
                          </button>
                          <button
                            type="button"
                            onClick={async () => {
                              await deleteAPIKey(k.id);
                              await loadAll();
                            }}
                            className="rounded border border-rose-500/30 p-1 text-rose-300 hover:bg-rose-500/15"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </div>

        {/* Ledger vs Audit Logs Tabs */}
        <div className="rounded-xl border border-slate-800/80 bg-[#0f1624]">
          <div className="flex items-center gap-2 border-b border-slate-800/80 px-4 py-2.5">
            <button
              type="button"
              onClick={() => setTab("ledger")}
              className={`rounded-lg px-3 py-1.5 text-xs font-medium ${
                tab === "ledger" ? "bg-indigo-500/20 text-indigo-300" : "text-slate-400 hover:text-slate-200"
              }`}
            >
              Immutable Quota Ledger ({ledger.length})
            </button>
            <button
              type="button"
              onClick={() => setTab("logs")}
              className={`rounded-lg px-3 py-1.5 text-xs font-medium ${
                tab === "logs" ? "bg-indigo-500/20 text-indigo-300" : "text-slate-400 hover:text-slate-200"
              }`}
            >
              Tenant Audit Logs ({logs.length})
            </button>
          </div>

          <div className="overflow-x-auto">
            {tab === "ledger" ? (
              <table className="w-full text-left text-xs">
                <thead className="border-b border-slate-800/80 text-slate-400">
                  <tr>
                    <th className="px-4 py-2.5 font-medium">Time</th>
                    <th className="px-4 py-2.5 font-medium">Request / Ref ID</th>
                    <th className="px-4 py-2.5 font-medium">Event Type</th>
                    <th className="px-4 py-2.5 font-medium">Tokens (P/C)</th>
                    <th className="px-4 py-2.5 text-right font-medium">Delta Quota</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-800/60 tabular-nums">
                  {ledger.map((e) => (
                    <tr key={`${e.id}-${e.request_id}`} className="hover:bg-slate-800/30">
                      <td className="px-4 py-2.5 text-slate-400">{formatTime(e.created_at)}</td>
                      <td className="px-4 py-2.5 font-mono text-[11px] text-slate-300">{e.request_id}</td>
                      <td className="px-4 py-2.5">
                        <span
                          className={`rounded px-1.5 py-0.5 font-medium ${
                            e.event_type === 2
                              ? "bg-emerald-500/15 text-emerald-300"
                              : e.event_type === 1
                                ? "bg-slate-700/50 text-slate-200"
                                : "bg-amber-500/15 text-amber-300"
                          }`}
                        >
                          {e.event_type === 2 ? "Admin Grant" : e.event_type === 1 ? "Settle Consume" : "Reconcile"}
                        </span>
                      </td>
                      <td className="px-4 py-2.5 text-slate-300">
                        {e.prompt_tokens} / {e.completion_tokens}
                      </td>
                      <td
                        className={`px-4 py-2.5 text-right font-semibold ${
                          e.delta_quota >= 0 ? "text-emerald-300" : "text-rose-300"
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
                <thead className="border-b border-slate-800/80 text-slate-400">
                  <tr>
                    <th className="px-4 py-2.5 font-medium">Time</th>
                    <th className="px-4 py-2.5 font-medium">Model</th>
                    <th className="px-4 py-2.5 font-medium">Reserved → Cost</th>
                    <th className="px-4 py-2.5 font-medium">TTFT</th>
                    <th className="px-4 py-2.5 font-medium">Finish Status</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-800/60 tabular-nums">
                  {logs.map((row) => (
                    <tr key={row.request_id} className="hover:bg-slate-800/30">
                      <td className="px-4 py-2.5 text-slate-400">{formatTime(row.created_at)}</td>
                      <td className="px-4 py-2.5 text-slate-200">{row.requested_model}</td>
                      <td className="px-4 py-2.5 text-slate-300">
                        {formatMicroQuota(row.reserved_quota)} → {formatMicroQuota(row.cost_quota)}
                      </td>
                      <td className="px-4 py-2.5 text-slate-300">{row.ttft_ms} ms</td>
                      <td className="px-4 py-2.5 text-slate-200">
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

      {/* Modals */}
      {showNewTenant && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 px-4">
          <div className="w-full max-w-md rounded-2xl border border-slate-700 bg-[#0f1624] p-6">
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-base font-semibold text-white">Create Enterprise Tenant</h2>
              <button type="button" onClick={() => setShowNewTenant(false)} className="text-slate-400 hover:text-white">
                <X className="h-5 w-5" />
              </button>
            </div>
            <form onSubmit={handleCreateTenant} className="space-y-3 text-xs">
              <div>
                <label className="mb-1 block text-slate-300">Workspace Name</label>
                <input
                  required
                  value={tenantName}
                  onChange={(e) => setTenantName(e.target.value)}
                  className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-white"
                />
              </div>
              <div>
                <label className="mb-1 block text-slate-300">Tier Group</label>
                <select
                  value={tenantTier}
                  onChange={(e) => setTenantTier(e.target.value)}
                  className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-white"
                >
                  <option value="default">default</option>
                  <option value="vip">vip (0.9x)</option>
                  <option value="enterprise">enterprise (0.8x)</option>
                </select>
              </div>
              <div>
                <label className="mb-1 block text-slate-300">Initial Credit (USD)</label>
                <input
                  type="number"
                  step="0.1"
                  value={tenantUSD}
                  onChange={(e) => setTenantUSD(Number(e.target.value))}
                  className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-white"
                />
              </div>
              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setShowNewTenant(false)}
                  className="rounded-lg border border-slate-700 px-4 py-2 text-slate-300"
                >
                  Cancel
                </button>
                <button type="submit" className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white">
                  Create
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {showGrant && activeTenant && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 px-4">
          <div className="w-full max-w-md rounded-2xl border border-slate-700 bg-[#0f1624] p-6">
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-base font-semibold text-white">Grant Quota to {activeTenant.name}</h2>
              <button type="button" onClick={() => setShowGrant(false)} className="text-slate-400 hover:text-white">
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
                    className="rounded border border-slate-700 bg-slate-800 px-3 py-1.5 text-slate-200 hover:bg-slate-700"
                  >
                    +${v}
                  </button>
                ))}
              </div>
              <div>
                <label className="mb-1 block text-slate-300">
                  Amount in USD ({formatMicroQuota(grantUSD * MICRO_QUOTA_PER_USD)})
                </label>
                <input
                  type="number"
                  step="0.01"
                  value={grantUSD}
                  onChange={(e) => setGrantUSD(Number(e.target.value))}
                  className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-white"
                />
              </div>
              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setShowGrant(false)}
                  className="rounded-lg border border-slate-700 px-4 py-2 text-slate-300"
                >
                  Cancel
                </button>
                <button type="submit" className="rounded-lg bg-emerald-600 px-4 py-2 font-semibold text-white">
                  Confirm Credit
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {showNewKey && activeTenant && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 px-4">
          <div className="w-full max-w-md rounded-2xl border border-slate-700 bg-[#0f1624] p-6">
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-base font-semibold text-white">Issue Key for {activeTenant.name}</h2>
              <button type="button" onClick={() => setShowNewKey(false)} className="text-slate-400 hover:text-white">
                <X className="h-5 w-5" />
              </button>
            </div>
            <form onSubmit={handleCreateKey} className="space-y-3 text-xs">
              <div>
                <label className="mb-1 block text-slate-300">Key Label</label>
                <input
                  required
                  value={keyName}
                  onChange={(e) => setKeyName(e.target.value)}
                  className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-white"
                />
              </div>
              <div className="grid grid-cols-3 gap-2">
                <div>
                  <label className="mb-1 block text-slate-300">RPM Limit</label>
                  <input
                    type="number"
                    value={keyRPM}
                    onChange={(e) => setKeyRPM(Number(e.target.value))}
                    className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-2.5 py-2 text-white"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-slate-300">TPM Limit</label>
                  <input
                    type="number"
                    value={keyTPM}
                    onChange={(e) => setKeyTPM(Number(e.target.value))}
                    className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-2.5 py-2 text-white"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-slate-300">Max Inflight</label>
                  <input
                    type="number"
                    value={keyMaxInf}
                    onChange={(e) => setKeyMaxInf(Number(e.target.value))}
                    className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-2.5 py-2 text-white"
                  />
                </div>
              </div>
              <div>
                <label className="mb-1 block text-slate-300">Sub-Cap (micro_quota, -1 = shared pool)</label>
                <input
                  type="number"
                  value={keyCap}
                  onChange={(e) => setKeyCap(Number(e.target.value))}
                  className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-white"
                />
              </div>
              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setShowNewKey(false)}
                  className="rounded-lg border border-slate-700 px-4 py-2 text-slate-300"
                >
                  Cancel
                </button>
                <button type="submit" className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white">
                  Generate Key
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </AppShell>
  );
}
