"use client";

import { useCallback, useEffect, useState } from "react";
import { AlertTriangle, Check, Copy, FileSearch, GitCommitHorizontal, RefreshCw, Search, X } from "lucide-react";

import { AppShell } from "@/components/AppShell";
import { getUsageLog, listTenants, listUsageLogs } from "@/lib/api";
import { formatDateTime, formatMicroQuota, formatTime } from "@/lib/format";
import type { Tenant, UsageLog } from "@/lib/types";

const STATUS_TABS = [
  { value: "", label: "全部请求" },
  { value: "error", label: "异常与拦截 (4xx/5xx)" },
  { value: "slow", label: "慢请求 (TTFT≥2s / 总≥5s)" },
  { value: "retried", label: "发生 Failover 重试" },
];

export default function LogsPage() {
  const [logs, setLogs] = useState<UsageLog[]>([]);
  const [tenants, setTenants] = useState<Tenant[]>([]);
  const [tenantId, setTenantId] = useState<number>(0);
  const [requestIdQuery, setRequestIdQuery] = useState("");
  const [modelQuery, setModelQuery] = useState("");
  const [statusClass, setStatusClass] = useState("");
  const [selected, setSelected] = useState<UsageLog | null>(null);
  const [loading, setLoading] = useState(false);
  const [copiedId, setCopiedId] = useState("");
  const [error, setError] = useState("");

  const loadLogs = useCallback(async () => {
    setLoading(true);
    try {
      const [items, ts] = await Promise.all([
        listUsageLogs({
          tenantId: tenantId > 0 ? tenantId : undefined,
          requestId: requestIdQuery,
          model: modelQuery,
          statusClass,
          limit: 100,
        }),
        listTenants(),
      ]);
      setLogs(items);
      setTenants(ts);
      setError("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "加载调用追踪日志失败");
    } finally {
      setLoading(false);
    }
  }, [tenantId, requestIdQuery, modelQuery, statusClass]);

  useEffect(() => {
    void loadLogs();
  }, [loadLogs]);

  const openDetail = async (row: UsageLog) => {
    setSelected(row);
    try {
      const fresh = await getUsageLog(row.request_id);
      setSelected(fresh);
    } catch {
      // Keep row snapshot if detail lookup fails transiently
    }
  };

  const copyText = (txt: string) => {
    void navigator.clipboard.writeText(txt);
    setCopiedId(txt);
    setTimeout(() => setCopiedId(""), 1400);
  };

  return (
    <AppShell>
      <div className="space-y-6">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div>
            <h1 className="flex items-center gap-2 text-2xl font-semibold tracking-tight text-slate-900 dark:text-white">
              <FileSearch className="h-6 w-6 text-indigo-600 dark:text-indigo-400" />
              全链路调用日志与排障回放
            </h1>
            <p className="text-sm text-slate-500 dark:text-slate-400">
              按 Request ID 精确检索、多渠道 Failover 重试轨迹还原、402/429 拦截诊断与脱敏摘要回放
            </p>
          </div>
          <button
            type="button"
            onClick={() => void loadLogs()}
            className="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 py-2 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-[#0f1624] dark:text-slate-200 dark:hover:bg-slate-800"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} />
            刷新列表
          </button>
        </div>

        {/* Filter Bar */}
        <div className="space-y-3 rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
          <div className="grid grid-cols-1 gap-3 md:grid-cols-3">
            <div className="relative">
              <Search className="pointer-events-none absolute left-3 top-2.5 h-3.5 w-3.5 text-slate-400 dark:text-slate-500" />
              <input
                value={requestIdQuery}
                onChange={(e) => setRequestIdQuery(e.target.value)}
                placeholder="按 Request ID 过滤（例如 019a...）"
                className="w-full rounded-lg border border-slate-300 bg-slate-50 py-2 pl-8 pr-3 text-xs text-slate-900 placeholder-slate-400 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white dark:placeholder-slate-500 dark:focus:bg-[#090d16]"
              />
            </div>
            <input
              value={modelQuery}
              onChange={(e) => setModelQuery(e.target.value)}
              placeholder="按模型名称过滤（例如 gpt-4o、deepseek）"
              className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-xs text-slate-900 placeholder-slate-400 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white dark:placeholder-slate-500 dark:focus:bg-[#090d16]"
            />
            <select
              value={tenantId}
              onChange={(e) => setTenantId(Number(e.target.value))}
              className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-xs text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
            >
              <option value={0}>全部企业租户</option>
              {tenants.map((t) => (
                <option key={t.id} value={t.id}>
                  #{t.id} {t.name} ({t.tier_group})
                </option>
              ))}
            </select>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {STATUS_TABS.map((t) => (
              <button
                key={t.value || "all"}
                type="button"
                onClick={() => setStatusClass(t.value)}
                className={`rounded-lg px-3 py-1.5 text-xs font-medium transition ${
                  statusClass === t.value
                    ? "bg-indigo-600 text-white shadow-sm"
                    : "border border-slate-200 bg-slate-50 text-slate-600 hover:bg-slate-100 hover:text-slate-900 dark:border-slate-800 dark:bg-[#090d16] dark:text-slate-400 dark:hover:text-slate-200"
                }`}
              >
                {t.label}
              </button>
            ))}
          </div>
        </div>

        {error && (
          <div className="rounded-xl border border-rose-200 bg-rose-50 px-4 py-3 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-300">
            {error}
          </div>
        )}

        {/* Logs Table */}
        <div className="rounded-xl border border-slate-200 bg-white shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-slate-200 bg-slate-50/70 text-slate-500 dark:border-slate-800/80 dark:bg-transparent dark:text-slate-400">
                <tr>
                  <th className="px-4 py-3 font-medium">时间</th>
                  <th className="px-4 py-3 font-medium">Request ID</th>
                  <th className="px-4 py-3 font-medium">入口 / 模型</th>
                  <th className="px-4 py-3 font-medium">命中渠道</th>
                  <th className="px-4 py-3 font-medium">状态与轨迹</th>
                  <th className="px-4 py-3 font-medium">TTFT / 总耗时</th>
                  <th className="px-4 py-3 text-right font-medium">消耗微元</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-200 tabular-nums dark:divide-slate-800/60">
                {logs.length === 0 ? (
                  <tr>
                    <td colSpan={7} className="px-4 py-10 text-center text-slate-500">
                      暂无符合当前筛选条件的请求日志。
                    </td>
                  </tr>
                ) : (
                  logs.map((row) => {
                    const isErr = row.status_code >= 400 || row.finish_status !== "ok";
                    return (
                      <tr
                        key={row.request_id}
                        onClick={() => void openDetail(row)}
                        className="cursor-pointer transition hover:bg-slate-50 dark:hover:bg-slate-800/40"
                      >
                        <td className="whitespace-nowrap px-4 py-2.5 text-slate-500 dark:text-slate-400">
                          {formatTime(row.created_at)}
                        </td>
                        <td className="px-4 py-2.5 font-mono text-[11px] text-indigo-600 dark:text-indigo-300">
                          <span className="inline-flex items-center gap-1.5">
                            {row.request_id.slice(0, 14)}…
                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation();
                                copyText(row.request_id);
                              }}
                              className="rounded p-0.5 text-slate-400 hover:text-slate-700 dark:text-slate-500 dark:hover:text-slate-200"
                              title="复制完整 Request ID"
                            >
                              {copiedId === row.request_id ? (
                                <Check className="h-3 w-3 text-emerald-500 dark:text-emerald-400" />
                              ) : (
                                <Copy className="h-3 w-3" />
                              )}
                            </button>
                          </span>
                        </td>
                        <td className="px-4 py-2.5">
                          <div className="font-medium text-slate-900 dark:text-white">{row.requested_model}</div>
                          <div className="text-[11px] text-slate-500">
                            {row.endpoint || "/v1/chat/completions"} · 租户 #{row.tenant_id}
                          </div>
                        </td>
                        <td className="px-4 py-2.5 text-slate-700 dark:text-slate-300">
                          {row.channel_id > 0 ? `#${row.channel_id} (${row.provider_type})` : "本地拦截"}
                        </td>
                        <td className="px-4 py-2.5">
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span
                              className={`rounded px-1.5 py-0.5 font-medium ${
                                isErr
                                  ? "bg-rose-50 text-rose-700 ring-1 ring-rose-200 dark:bg-rose-500/15 dark:text-rose-300 dark:ring-0"
                                  : "bg-emerald-50 text-emerald-700 ring-1 ring-emerald-200 dark:bg-emerald-500/15 dark:text-emerald-300 dark:ring-0"
                              }`}
                            >
                              {row.status_code} · {row.finish_status}
                            </span>
                            {row.retry_count > 0 && (
                              <span className="rounded bg-amber-50 px-1.5 py-0.5 text-[10px] font-semibold text-amber-700 ring-1 ring-amber-200 dark:bg-amber-500/15 dark:text-amber-300 dark:ring-0">
                                重试 {row.retry_count} 次
                              </span>
                            )}
                          </div>
                          {row.error_code && (
                            <div className="mt-0.5 font-mono text-[10px] text-rose-600 dark:text-rose-300/80">{row.error_code}</div>
                          )}
                        </td>
                        <td className="px-4 py-2.5 text-slate-700 dark:text-slate-300">
                          {row.ttft_ms} ms / {row.total_latency_ms} ms
                        </td>
                        <td className="px-4 py-2.5 text-right font-medium text-slate-800 dark:text-slate-200">
                          {formatMicroQuota(row.cost_quota)}
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>
        </div>
      </div>

      {/* Trace Inspector Drawer */}
      {selected && (
        <div
          className="fixed inset-0 z-50 flex justify-end bg-slate-900/40 backdrop-blur-xs dark:bg-black/60"
          onClick={() => setSelected(null)}
        >
          <div
            className="flex h-full w-full max-w-2xl flex-col overflow-y-auto border-l border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-800 dark:bg-[#0b101b] dark:shadow-none"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-start justify-between border-b border-slate-200 pb-4 dark:border-slate-800">
              <div>
                <div className="text-xs font-medium text-indigo-600 dark:text-indigo-400">全链路排障快照</div>
                <h2 className="mt-1 font-mono text-sm font-semibold text-slate-900 dark:text-white">{selected.request_id}</h2>
                <div className="mt-1 text-xs text-slate-500 dark:text-slate-400">{formatDateTime(selected.created_at)}</div>
              </div>
              <button
                type="button"
                onClick={() => setSelected(null)}
                className="rounded-lg border border-slate-200 p-1.5 text-slate-500 hover:bg-slate-100 hover:text-slate-900 dark:border-slate-800 dark:text-slate-400 dark:hover:bg-slate-800 dark:hover:text-white"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="mt-5 space-y-5 text-xs">
              {/* Key Stats Grid */}
              <div className="grid grid-cols-2 gap-3 sm:grid-cols-3">
                <div className="rounded-lg border border-slate-200 bg-slate-50 p-3 dark:border-slate-800 dark:bg-[#0f1624]">
                  <div className="text-slate-500 dark:text-slate-400">入口与模型</div>
                  <div className="mt-1 font-semibold text-slate-900 dark:text-white">{selected.requested_model}</div>
                  <div className="text-[11px] text-slate-500">
                    {selected.endpoint || "/v1/chat/completions"}
                  </div>
                </div>
                <div className="rounded-lg border border-slate-200 bg-slate-50 p-3 dark:border-slate-800 dark:bg-[#0f1624]">
                  <div className="text-slate-500 dark:text-slate-400">延迟拆解 (TTFT / 总)</div>
                  <div className="mt-1 font-semibold text-slate-900 tabular-nums dark:text-white">
                    {selected.ttft_ms} ms / {selected.total_latency_ms} ms
                  </div>
                  <div className="text-[11px] text-slate-500">
                    {selected.is_stream ? "SSE 流式响应" : "同步 JSON"}
                  </div>
                </div>
                <div className="rounded-lg border border-slate-200 bg-slate-50 p-3 dark:border-slate-800 dark:bg-[#0f1624]">
                  <div className="text-slate-500 dark:text-slate-400">配额与 Token</div>
                  <div className="mt-1 font-semibold text-emerald-700 tabular-nums dark:text-emerald-300">
                    {formatMicroQuota(selected.cost_quota)}
                  </div>
                  <div className="text-[11px] text-slate-500 tabular-nums">
                    In {selected.prompt_tokens} / Out {selected.completion_tokens}（预冻{" "}
                    {formatMicroQuota(selected.reserved_quota)}）
                  </div>
                </div>
              </div>

              {/* Error Detail */}
              {(selected.error_code || selected.error_detail) && (
                <div className="rounded-xl border border-rose-200 bg-rose-50 p-4 dark:border-rose-500/30 dark:bg-rose-500/10">
                  <div className="flex items-center gap-2 font-semibold text-rose-800 dark:text-rose-200">
                    <AlertTriangle className="h-4 w-4" />
                    错误诊断信息（已自动打码脱敏）
                  </div>
                  <div className="mt-1 font-mono text-[11px] text-rose-700 dark:text-rose-300">
                    HTTP {selected.status_code} · {selected.error_code || selected.finish_status}
                  </div>
                  {selected.error_detail && (
                    <pre className="mt-2 whitespace-pre-wrap break-all rounded-lg border border-rose-200/80 bg-white p-2.5 font-mono text-[11px] text-rose-800 dark:border-0 dark:bg-black/30 dark:text-rose-100">
                      {selected.error_detail}
                    </pre>
                  )}
                </div>
              )}

              {/* Failover Attempts Timeline */}
              <div className="rounded-xl border border-slate-200 bg-slate-50 p-4 dark:border-slate-800 dark:bg-[#0f1624]">
                <div className="mb-3 flex items-center gap-2 font-semibold text-slate-900 dark:text-white">
                  <GitCommitHorizontal className="h-4 w-4 text-amber-500 dark:text-amber-400" />
                  上游路由与故障转移轨迹 ({selected.attempts?.length ?? 0} 次尝试)
                </div>
                {!selected.attempts || selected.attempts.length === 0 ? (
                  <div className="text-slate-500">
                    该请求未到达上游渠道即被前置拦截（或为旧版历史日志）。
                  </div>
                ) : (
                  <div className="space-y-2.5">
                    {selected.attempts.map((att) => {
                      const ok = att.status_code >= 200 && att.status_code < 400;
                      return (
                        <div
                          key={`${att.attempt}-${att.channel_id}`}
                          className="rounded-lg border border-slate-200 bg-white p-3 dark:border-slate-800/90 dark:bg-[#090d16]"
                        >
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <div className="flex items-center gap-2">
                              <span className="rounded bg-slate-100 px-1.5 py-0.5 font-mono text-[11px] text-slate-700 dark:bg-slate-800 dark:text-slate-300">
                                尝试 #{att.attempt}
                              </span>
                              <span className="font-medium text-slate-900 dark:text-white">
                                渠道 #{att.channel_id} ({att.provider})
                              </span>
                              <span className="text-slate-500 dark:text-slate-400">→ {att.model}</span>
                            </div>
                            <div className="flex items-center gap-2 tabular-nums">
                              <span className="text-slate-500 dark:text-slate-400">{att.latency_ms} ms</span>
                              <span
                                className={`rounded px-1.5 py-0.5 font-semibold ${
                                  ok
                                    ? "bg-emerald-50 text-emerald-700 ring-1 ring-emerald-200 dark:bg-emerald-500/15 dark:text-emerald-300 dark:ring-0"
                                    : "bg-rose-50 text-rose-700 ring-1 ring-rose-200 dark:bg-rose-500/15 dark:text-rose-300 dark:ring-0"
                                }`}
                              >
                                HTTP {att.status_code}
                              </span>
                            </div>
                          </div>
                          {att.error && (
                            <div className="mt-2 font-mono text-[11px] text-rose-600 dark:text-rose-300/90">{att.error}</div>
                          )}
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>

              {/* Request & Response Summaries */}
              <div className="grid grid-cols-1 gap-4">
                <div className="rounded-xl border border-slate-200 bg-slate-50 p-4 dark:border-slate-800 dark:bg-[#0f1624]">
                  <div className="mb-2 font-semibold text-slate-700 dark:text-slate-300">请求摘要（已自动脱敏拦截 Key）</div>
                  <pre className="max-h-44 overflow-auto whitespace-pre-wrap break-all rounded-lg border border-slate-200 bg-white p-3 font-mono text-[11px] text-slate-800 dark:border-0 dark:bg-[#090d16] dark:text-slate-200">
                    {selected.request_summary || "（无摘要记录）"}
                  </pre>
                </div>
                <div className="rounded-xl border border-slate-200 bg-slate-50 p-4 dark:border-slate-800 dark:bg-[#0f1624]">
                  <div className="mb-2 font-semibold text-slate-700 dark:text-slate-300">响应预览摘要</div>
                  <pre className="max-h-44 overflow-auto whitespace-pre-wrap break-all rounded-lg border border-slate-200 bg-white p-3 font-mono text-[11px] text-emerald-800 dark:border-0 dark:bg-[#090d16] dark:text-emerald-200/90">
                    {selected.response_summary || "（无响应内容或前置异常拦截）"}
                  </pre>
                </div>
              </div>
            </div>
          </div>
        </div>
      )}
    </AppShell>
  );
}
