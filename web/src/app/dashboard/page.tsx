"use client";

import { useCallback, useEffect, useState } from "react";
import Link from "next/link";
import {
  Area,
  AreaChart,
  Bar,
  BarChart,
  CartesianGrid,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import { RefreshCw, Rocket, Sparkles, Zap } from "lucide-react";

import { AppShell } from "@/components/AppShell";
import {
  bootstrapDemoTopology,
  fetchMetricsOverview,
  listChannels,
  listUsageLogs,
} from "@/lib/api";
import { formatMicroQuota, formatNumber, formatTime, formatUSD } from "@/lib/format";
import type { Channel, MetricsOverview, UsageLog } from "@/lib/types";

export default function DashboardPage() {
  const [hours, setHours] = useState<number>(24);
  const [overview, setOverview] = useState<MetricsOverview | null>(null);
  const [logs, setLogs] = useState<UsageLog[]>([]);
  const [channels, setChannels] = useState<Channel[]>([]);
  const [loading, setLoading] = useState(true);
  const [bootstrapping, setBootstrapping] = useState(false);
  const [bannerMsg, setBannerMsg] = useState("");
  const [error, setError] = useState("");

  const loadData = useCallback(async () => {
    try {
      const [ov, recentLogs, chs] = await Promise.all([
        fetchMetricsOverview(hours),
        listUsageLogs({ limit: 20 }),
        listChannels(),
      ]);
      setOverview(ov);
      setLogs(recentLogs);
      setChannels(chs);
      setError("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load dashboard metrics");
    } finally {
      setLoading(false);
    }
  }, [hours]);

  useEffect(() => {
    void loadData();
    const timer = setInterval(() => void loadData(), 5000);
    return () => clearInterval(timer);
  }, [loadData]);

  const handleBootstrap = async () => {
    setBootstrapping(true);
    setBannerMsg("");
    try {
      const res = await bootstrapDemoTopology();
      setBannerMsg(
        `Demo topology ready (${res.channelsCreated} channels created, Playground key ${res.rawKey.slice(0, 14)}... saved).`,
      );
      await loadData();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Bootstrap failed");
    } finally {
      setBootstrapping(false);
    }
  };

  const totalTokens = (overview?.total_prompt_tokens || 0) + (overview?.total_completion_tokens || 0);
  const successRate =
    overview && overview.total_requests > 0
      ? ((overview.success_requests / overview.total_requests) * 100).toFixed(1)
      : "100.0";

  return (
    <AppShell>
      <div className="space-y-6">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div>
            <h1 className="text-2xl font-semibold tracking-tight text-white">Observability Overview</h1>
            <p className="text-sm text-slate-400">
              Real-time gateway throughput, TTFT tail latency percentiles, and settled audit ledger
            </p>
          </div>
          <div className="flex items-center gap-2">
            {[1, 24, 168].map((h) => (
              <button
                key={h}
                type="button"
                onClick={() => setHours(h)}
                className={`rounded-lg border px-3 py-1.5 text-xs font-medium transition ${
                  hours === h
                    ? "border-indigo-500/50 bg-indigo-500/20 text-indigo-200"
                    : "border-slate-800 bg-[#0f1624] text-slate-400 hover:text-slate-200"
                }`}
              >
                {h === 1 ? "Last 1h" : h === 24 ? "Last 24h" : "Last 7d"}
              </button>
            ))}
            <button
              type="button"
              onClick={() => void loadData()}
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-800 bg-[#0f1624] px-3 py-1.5 text-xs font-medium text-slate-300 hover:bg-slate-800"
            >
              <RefreshCw className="h-3.5 w-3.5" />
              Refresh
            </button>
          </div>
        </div>

        {!loading && channels.length === 0 && (
          <div className="flex flex-wrap items-center justify-between gap-4 rounded-xl border border-indigo-500/30 bg-indigo-500/10 p-4">
            <div className="flex items-start gap-3">
              <Rocket className="mt-0.5 h-5 w-5 text-indigo-400" />
              <div>
                <div className="text-sm font-semibold text-indigo-200">
                  No upstream channels configured yet
                </div>
                <p className="text-xs text-slate-300">
                  Make sure <code className="rounded bg-slate-900 px-1.5 py-0.5">mock-upstream</code> is listening on{" "}
                  <code className="rounded bg-slate-900 px-1.5 py-0.5">127.0.0.1:19090</code>, then click Bootstrap to
                  create primary OpenAI + backup Anthropic failover channels and an API key.
                </p>
              </div>
            </div>
            <button
              type="button"
              onClick={handleBootstrap}
              disabled={bootstrapping}
              className="inline-flex items-center gap-2 rounded-lg bg-indigo-600 px-4 py-2 text-xs font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
            >
              <Sparkles className="h-4 w-4" />
              {bootstrapping ? "Bootstrapping..." : "1-Click Bootstrap Demo Topology"}
            </button>
          </div>
        )}

        {bannerMsg && (
          <div className="flex items-center justify-between rounded-xl border border-emerald-500/30 bg-emerald-500/10 px-4 py-3 text-xs text-emerald-200">
            <span>{bannerMsg}</span>
            <Link href="/playground" className="font-semibold underline hover:text-white">
              Open Playground →
            </Link>
          </div>
        )}

        {error && (
          <div className="rounded-xl border border-rose-500/30 bg-rose-500/10 px-4 py-3 text-xs text-rose-300">
            {error}
          </div>
        )}

        {/* KPI Cards */}
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
          <div className="rounded-xl border border-slate-800/80 bg-[#0f1624] p-4">
            <div className="text-xs font-medium text-slate-400">Total Requests</div>
            <div className="mt-2 flex items-baseline justify-between">
              <div className="text-2xl font-semibold text-white tabular-nums">
                {formatNumber(overview?.total_requests || 0)}
              </div>
              <span className="rounded-full bg-emerald-500/10 px-2 py-0.5 text-xs font-medium text-emerald-300 tabular-nums">
                {successRate}% OK
              </span>
            </div>
            <div className="mt-1 text-xs text-slate-500 tabular-nums">
              {formatNumber(overview?.success_requests || 0)} succeeded
            </div>
          </div>

          <div className="rounded-xl border border-slate-800/80 bg-[#0f1624] p-4">
            <div className="text-xs font-medium text-slate-400">Total Tokens</div>
            <div className="mt-2 text-2xl font-semibold text-white tabular-nums">{formatNumber(totalTokens)}</div>
            <div className="mt-1 text-xs text-slate-500 tabular-nums">
              Prompt {formatNumber(overview?.total_prompt_tokens || 0)} · Comp{" "}
              {formatNumber(overview?.total_completion_tokens || 0)}
            </div>
          </div>

          <div className="rounded-xl border border-slate-800/80 bg-[#0f1624] p-4">
            <div className="text-xs font-medium text-slate-400">Settled Spend</div>
            <div className="mt-2 text-2xl font-semibold text-white tabular-nums">
              {formatUSD(overview?.total_cost_quota || 0)}
            </div>
            <div className="mt-1 text-xs text-slate-500 tabular-nums">
              {formatMicroQuota(overview?.total_cost_quota || 0)}
            </div>
          </div>

          <div className="rounded-xl border border-slate-800/80 bg-[#0f1624] p-4">
            <div className="text-xs font-medium text-slate-400">TTFT Latency (P50 / P95 / P99)</div>
            <div className="mt-2 text-2xl font-semibold text-white tabular-nums">
              {overview ? `${overview.p50_ttft_ms} / ${overview.p95_ttft_ms} / ${overview.p99_ttft_ms} ms` : "0 ms"}
            </div>
            <div className="mt-1 text-xs text-slate-500 tabular-nums">
              Mean {(overview?.avg_ttft_ms || 0).toFixed(1)} ms
            </div>
          </div>
        </div>

        {/* Charts */}
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          <div className="rounded-xl border border-slate-800/80 bg-[#0f1624] p-4">
            <div className="mb-3 flex items-center justify-between">
              <h2 className="text-sm font-semibold text-slate-200">Request & Token Throughput</h2>
              <span className="text-xs text-slate-500">Time-series buckets</span>
            </div>
            <div className="h-64 w-full">
              {overview && overview.timeseries.length > 0 ? (
                <ResponsiveContainer width="100%" height="100%">
                  <AreaChart data={overview.timeseries}>
                    <defs>
                      <linearGradient id="reqGrad" x1="0" y1="0" x2="0" y2="1">
                        <stop offset="5%" stopColor="#6366f1" stopOpacity={0.35} />
                        <stop offset="95%" stopColor="#6366f1" stopOpacity={0} />
                      </linearGradient>
                    </defs>
                    <CartesianGrid strokeDasharray="3 3" stroke="#1e293b" />
                    <XAxis dataKey="bucket" stroke="#64748b" fontSize={11} />
                    <YAxis yAxisId="left" stroke="#64748b" fontSize={11} />
                    <YAxis yAxisId="right" orientation="right" stroke="#64748b" fontSize={11} />
                    <Tooltip
                      contentStyle={{
                        backgroundColor: "#0c121e",
                        borderColor: "#334155",
                        borderRadius: "8px",
                        fontSize: "12px",
                      }}
                    />
                    <Area
                      yAxisId="left"
                      type="monotone"
                      dataKey="requests"
                      name="Requests"
                      stroke="#818cf8"
                      fill="url(#reqGrad)"
                      strokeWidth={2}
                    />
                    <Area
                      yAxisId="right"
                      type="monotone"
                      dataKey="tokens"
                      name="Tokens"
                      stroke="#34d399"
                      fillOpacity={0}
                      strokeWidth={2}
                    />
                  </AreaChart>
                </ResponsiveContainer>
              ) : (
                <div className="flex h-full items-center justify-center text-xs text-slate-500">
                  Send requests in the Playground to populate throughput charts.
                </div>
              )}
            </div>
          </div>

          <div className="rounded-xl border border-slate-800/80 bg-[#0f1624] p-4">
            <div className="mb-3 flex items-center justify-between">
              <h2 className="text-sm font-semibold text-slate-200">TTFT Latency Trend & Channel Split</h2>
              <span className="text-xs text-slate-500">Avg vs P95 (ms)</span>
            </div>
            <div className="h-52 w-full">
              {overview && overview.timeseries.length > 0 ? (
                <ResponsiveContainer width="100%" height="100%">
                  <BarChart data={overview.timeseries}>
                    <CartesianGrid strokeDasharray="3 3" stroke="#1e293b" />
                    <XAxis dataKey="bucket" stroke="#64748b" fontSize={11} />
                    <YAxis stroke="#64748b" fontSize={11} />
                    <Tooltip
                      contentStyle={{
                        backgroundColor: "#0c121e",
                        borderColor: "#334155",
                        borderRadius: "8px",
                        fontSize: "12px",
                      }}
                    />
                    <Bar dataKey="avg_ttft_ms" name="Avg TTFT (ms)" fill="#38bdf8" radius={[4, 4, 0, 0]} />
                    <Bar dataKey="p95_ttft_ms" name="P95 TTFT (ms)" fill="#f59e0b" radius={[4, 4, 0, 0]} />
                  </BarChart>
                </ResponsiveContainer>
              ) : (
                <div className="flex h-full items-center justify-center text-xs text-slate-500">
                  No TTFT samples yet.
                </div>
              )}
            </div>
            <div className="mt-3 flex flex-wrap gap-2 border-t border-slate-800/80 pt-3">
              {(overview?.channel_distribution || []).map((ch) => (
                <div
                  key={ch.channel_id}
                  className="inline-flex items-center gap-1.5 rounded-lg border border-slate-800 bg-[#090d16] px-2.5 py-1 text-xs text-slate-300 tabular-nums"
                >
                  <Zap className="h-3 w-3 text-indigo-400" />
                  Ch #{ch.channel_id} ({ch.provider_type}): {ch.requests} req · {formatNumber(ch.tokens)} tok
                </div>
              ))}
            </div>
          </div>
        </div>

        {/* Recent Usage Audit Logs */}
        <div className="rounded-xl border border-slate-800/80 bg-[#0f1624]">
          <div className="flex items-center justify-between border-b border-slate-800/80 px-4 py-3">
            <h2 className="text-sm font-semibold text-slate-200">Recent Audit Logs</h2>
            <span className="text-xs text-slate-500">Latest 20 settled events</span>
          </div>
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-slate-800/80 text-slate-400">
                <tr>
                  <th className="px-4 py-2.5 font-medium">Time</th>
                  <th className="px-4 py-2.5 font-medium">Request ID</th>
                  <th className="px-4 py-2.5 font-medium">Channel</th>
                  <th className="px-4 py-2.5 font-medium">Model</th>
                  <th className="px-4 py-2.5 font-medium">Tokens (P/C)</th>
                  <th className="px-4 py-2.5 font-medium">TTFT / Total</th>
                  <th className="px-4 py-2.5 font-medium">Retries</th>
                  <th className="px-4 py-2.5 font-medium">Status</th>
                  <th className="px-4 py-2.5 text-right font-medium">Cost</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-800/60 tabular-nums">
                {logs.length === 0 ? (
                  <tr>
                    <td colSpan={9} className="px-4 py-8 text-center text-slate-500">
                      No requests recorded yet.
                    </td>
                  </tr>
                ) : (
                  logs.map((row) => (
                    <tr key={row.request_id} className="hover:bg-slate-800/30">
                      <td className="px-4 py-2.5 text-slate-400">{formatTime(row.created_at)}</td>
                      <td className="px-4 py-2.5 font-mono text-[11px] text-slate-300">
                        {row.request_id.slice(0, 14)}...
                      </td>
                      <td className="px-4 py-2.5 text-slate-300">
                        #{row.channel_id} ({row.provider_type || "-"})
                      </td>
                      <td className="px-4 py-2.5 text-slate-200">{row.requested_model}</td>
                      <td className="px-4 py-2.5 text-slate-300">
                        {row.prompt_tokens} / {row.completion_tokens}
                      </td>
                      <td className="px-4 py-2.5 text-slate-300">
                        {row.ttft_ms}ms / {row.total_latency_ms}ms
                      </td>
                      <td className="px-4 py-2.5">
                        {row.retry_count > 0 ? (
                          <span className="rounded bg-amber-500/15 px-1.5 py-0.5 text-amber-300">
                            {row.retry_count} failover
                          </span>
                        ) : (
                          <span className="text-slate-500">0</span>
                        )}
                      </td>
                      <td className="px-4 py-2.5">
                        <span
                          className={`rounded px-1.5 py-0.5 font-medium ${
                            row.status_code >= 200 && row.status_code < 300
                              ? "bg-emerald-500/15 text-emerald-300"
                              : "bg-rose-500/15 text-rose-300"
                          }`}
                        >
                          {row.status_code} · {row.finish_status}
                        </span>
                      </td>
                      <td className="px-4 py-2.5 text-right text-slate-200">
                        {formatMicroQuota(row.cost_quota)}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </div>
      </div>
    </AppShell>
  );
}
