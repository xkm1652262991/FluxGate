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
      setError(err instanceof Error ? err.message : "加载租户配额账本失败");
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
      setError(err instanceof Error ? err.message : "创建租户失败");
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
      setError(err instanceof Error ? err.message : "签发 API 密钥失败");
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
            <h1 className="text-2xl font-semibold tracking-tight text-white">企业租户与分布式配额账本</h1>
            <p className="text-sm text-slate-400">
              对比 Redis 实时热余额、流式预冻结金额与数据库不可变结算账本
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
              授信充值
            </button>
            <button
              type="button"
              onClick={() => setShowNewTenant(true)}
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-700 bg-[#0f1624] px-3 py-2 text-xs font-medium text-slate-200 hover:bg-slate-800"
            >
              <Plus className="h-3.5 w-3.5" />
              新建租户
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
                <span>Redis 实时可用余额</span>
                <span className="rounded bg-indigo-500/15 px-1.5 py-0.5 text-[10px] text-indigo-300">
                  {activeTenant.runtime_available !== undefined ? "Lua 热缓存" : "冷态（镜像库）"}
                </span>
              </div>
              <div className="mt-2 text-2xl font-semibold text-white tabular-nums">{formatUSD(redisAvail)}</div>
              <div className="mt-1 text-xs text-slate-500 tabular-nums">{formatMicroQuota(redisAvail)}</div>
            </div>

            <div className="rounded-xl border border-slate-800/80 bg-[#0f1624] p-4">
              <div className="flex items-center justify-between text-xs text-slate-400">
                <span>Redis 流式预冻结中</span>
                <span className="rounded bg-amber-500/15 px-1.5 py-0.5 text-[10px] text-amber-300">
                  两阶段 Reserve
                </span>
              </div>
              <div className="mt-2 text-2xl font-semibold text-amber-300 tabular-nums">
                {formatMicroQuota(redisFrozen)}
              </div>
              <div className="mt-1 text-xs text-slate-500 tabular-nums">
                {formatUSD(redisFrozen)} 冻结于活跃 SSE 流中
              </div>
            </div>

            <div className="rounded-xl border border-slate-800/80 bg-[#0f1624] p-4">
              <div className="flex items-center justify-between text-xs text-slate-400">
                <span>数据库已结算账本</span>
                <span className="text-xs text-slate-400 tabular-nums">已消耗 {usedPct.toFixed(2)}%</span>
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
                新 API 密钥已签发（请立即复制 —— 服务端仅存 SHA-256 哈希）：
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
        <div className="rounded-xl border border-slate-800/80 bg-[#0f1624]">
          <div className="flex items-center justify-between border-b border-slate-800/80 px-4 py-3">
            <div className="flex items-center gap-2 text-sm font-semibold text-white">
              <KeyRound className="h-4 w-4 text-indigo-400" />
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
              <thead className="border-b border-slate-800/80 text-slate-400">
                <tr>
                  <th className="px-4 py-2.5 font-medium">名称 / 前缀</th>
                  <th className="px-4 py-2.5 font-medium">状态</th>
                  <th className="px-4 py-2.5 font-medium">限流阈值 (RPM / TPM / 并发)</th>
                  <th className="px-4 py-2.5 font-medium">配额消耗</th>
                  <th className="px-4 py-2.5 text-right font-medium">操作</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-800/60 tabular-nums">
                {keys.length === 0 ? (
                  <tr>
                    <td colSpan={5} className="px-4 py-8 text-center text-slate-500">
                      当前租户暂未签发任何 API 密钥。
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
                          {k.status === 1 ? "启用" : "停用"}
                        </span>
                      </td>
                      <td className="px-4 py-2.5 text-slate-300">
                        {formatNumber(k.rpm_limit)} / {formatNumber(k.tpm_limit)} / {k.max_inflight}
                      </td>
                      <td className="px-4 py-2.5 text-slate-300">
                        {formatMicroQuota(k.used_quota)} /{" "}
                        {k.quota_limit < 0 ? "不限（共享租户池）" : formatMicroQuota(k.quota_limit)}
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
                            {k.status === 1 ? "停用" : "启用"}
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
              不可变资金流水 ({ledger.length})
            </button>
            <button
              type="button"
              onClick={() => setTab("logs")}
              className={`rounded-lg px-3 py-1.5 text-xs font-medium ${
                tab === "logs" ? "bg-indigo-500/20 text-indigo-300" : "text-slate-400 hover:text-slate-200"
              }`}
            >
              租户请求审计 ({logs.length})
            </button>
          </div>

          <div className="overflow-x-auto">
            {tab === "ledger" ? (
              <table className="w-full text-left text-xs">
                <thead className="border-b border-slate-800/80 text-slate-400">
                  <tr>
                    <th className="px-4 py-2.5 font-medium">时间</th>
                    <th className="px-4 py-2.5 font-medium">请求 / 关联单号</th>
                    <th className="px-4 py-2.5 font-medium">流水类型</th>
                    <th className="px-4 py-2.5 font-medium">Token (输入/输出)</th>
                    <th className="px-4 py-2.5 text-right font-medium">额度变动</th>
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
                          {e.event_type === 2 ? "管理员充值" : e.event_type === 1 ? "消费结算" : "对账冲正"}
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
                    <th className="px-4 py-2.5 font-medium">时间</th>
                    <th className="px-4 py-2.5 font-medium">模型</th>
                    <th className="px-4 py-2.5 font-medium">预冻 → 实扣</th>
                    <th className="px-4 py-2.5 font-medium">TTFT</th>
                    <th className="px-4 py-2.5 font-medium">完成状态</th>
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
              <h2 className="text-base font-semibold text-white">新建企业租户工作空间</h2>
              <button type="button" onClick={() => setShowNewTenant(false)} className="text-slate-400 hover:text-white">
                <X className="h-5 w-5" />
              </button>
            </div>
            <form onSubmit={handleCreateTenant} className="space-y-3 text-xs">
              <div>
                <label className="mb-1 block text-slate-300">工作空间名称</label>
                <input
                  required
                  value={tenantName}
                  onChange={(e) => setTenantName(e.target.value)}
                  className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-white"
                />
              </div>
              <div>
                <label className="mb-1 block text-slate-300">路由等级分组</label>
                <select
                  value={tenantTier}
                  onChange={(e) => setTenantTier(e.target.value)}
                  className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-white"
                >
                  <option value="default">default（默认）</option>
                  <option value="vip">vip（9折）</option>
                  <option value="enterprise">enterprise（8折）</option>
                </select>
              </div>
              <div>
                <label className="mb-1 block text-slate-300">初始授信额度 (USD)</label>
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
                  取消
                </button>
                <button type="submit" className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white">
                  创 建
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
              <h2 className="text-base font-semibold text-white">为「{activeTenant.name}」授信充值</h2>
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
                  充值金额 (USD)（约合 {formatMicroQuota(grantUSD * MICRO_QUOTA_PER_USD)}）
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
                  取消
                </button>
                <button type="submit" className="rounded-lg bg-emerald-600 px-4 py-2 font-semibold text-white">
                  确认入账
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
              <h2 className="text-base font-semibold text-white">为「{activeTenant.name}」签发密钥</h2>
              <button type="button" onClick={() => setShowNewKey(false)} className="text-slate-400 hover:text-white">
                <X className="h-5 w-5" />
              </button>
            </div>
            <form onSubmit={handleCreateKey} className="space-y-3 text-xs">
              <div>
                <label className="mb-1 block text-slate-300">密钥备注名</label>
                <input
                  required
                  value={keyName}
                  onChange={(e) => setKeyName(e.target.value)}
                  className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-white"
                />
              </div>
              <div className="grid grid-cols-3 gap-2">
                <div>
                  <label className="mb-1 block text-slate-300">每分钟请求限流 (RPM)</label>
                  <input
                    type="number"
                    value={keyRPM}
                    onChange={(e) => setKeyRPM(Number(e.target.value))}
                    className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-2.5 py-2 text-white"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-slate-300">每分钟 Token 限流 (TPM)</label>
                  <input
                    type="number"
                    value={keyTPM}
                    onChange={(e) => setKeyTPM(Number(e.target.value))}
                    className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-2.5 py-2 text-white"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-slate-300">最大并发数</label>
                  <input
                    type="number"
                    value={keyMaxInf}
                    onChange={(e) => setKeyMaxInf(Number(e.target.value))}
                    className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-2.5 py-2 text-white"
                  />
                </div>
              </div>
              <div>
                <label className="mb-1 block text-slate-300">子配额上限（micro_quota，-1 表示共享租户池）</label>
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
                  取消
                </button>
                <button type="submit" className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white">
                  生成密钥
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </AppShell>
  );
}
