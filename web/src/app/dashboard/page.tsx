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
import { useTheme } from "@/components/ThemeProvider";
import {
  bootstrapDemoTopology,
  fetchMetricsOverview,
  listChannels,
  listUsageLogs,
} from "@/lib/api";
import { formatMicroQuota, formatNumber, formatTime, formatUSD } from "@/lib/format";
import type { Channel, MetricsOverview, UsageLog } from "@/lib/types";

export default function DashboardPage() {
  const { theme } = useTheme();
  const isDark = theme === "dark";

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
      setError(err instanceof Error ? err.message : "加载仪表盘指标失败");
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
        `演示拓扑已就绪（已创建 ${res.channelsCreated} 条渠道，演练场密钥 ${res.rawKey.slice(0, 14)}... 已保存）。`,
      );
      await loadData();
    } catch (err) {
      setError(err instanceof Error ? err.message : "初始化演示拓扑失败");
    } finally {
      setBootstrapping(false);
    }
  };

  const totalTokens = (overview?.total_prompt_tokens || 0) + (overview?.total_completion_tokens || 0);
  const successRate =
    overview && overview.total_requests > 0
      ? ((overview.success_requests / overview.total_requests) * 100).toFixed(1)
      : "100.0";

  const gridStroke = isDark ? "#1e293b" : "#e2e8f0";
  const axisStroke = isDark ? "#64748b" : "#94a3b8";
  const tooltipStyle = isDark
    ? {
        backgroundColor: "#0c121e",
        borderColor: "#334155",
        borderRadius: "8px",
        fontSize: "12px",
        color: "#e2e8f0",
      }
    : {
        backgroundColor: "#ffffff",
        borderColor: "#cbd5e1",
        borderRadius: "8px",
        fontSize: "12px",
        color: "#0f172a",
        boxShadow: "0 4px 12px rgba(15, 23, 42, 0.08)",
      };

  return (
    <AppShell>
      <div className="space-y-6">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div>
            <h1 className="text-2xl font-semibold tracking-tight text-slate-900 dark:text-white">可观测性总览</h1>
            <p className="text-sm text-slate-500 dark:text-slate-400">
              实时网关请求吞吐、首字延迟 (TTFT) 分位数与已结算审计流水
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
                    ? "border-indigo-300 bg-indigo-50 text-indigo-700 dark:border-indigo-500/50 dark:bg-indigo-500/20 dark:text-indigo-200"
                    : "border-slate-200 bg-white text-slate-600 hover:bg-slate-50 hover:text-slate-900 dark:border-slate-800 dark:bg-[#0f1624] dark:text-slate-400 dark:hover:text-slate-200"
                }`}
              >
                {h === 1 ? "近 1 小时" : h === 24 ? "近 24 小时" : "近 7 天"}
              </button>
            ))}
            <button
              type="button"
              onClick={() => void loadData()}
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-800 dark:bg-[#0f1624] dark:text-slate-300 dark:hover:bg-slate-800"
            >
              <RefreshCw className="h-3.5 w-3.5" />
              刷新
            </button>
          </div>
        </div>

        {!loading && channels.length === 0 && (
          <div className="flex flex-wrap items-center justify-between gap-4 rounded-xl border border-indigo-200 bg-indigo-50/80 p-4 dark:border-indigo-500/30 dark:bg-indigo-500/10">
            <div className="flex items-start gap-3">
              <Rocket className="mt-0.5 h-5 w-5 text-indigo-600 dark:text-indigo-400" />
              <div>
                <div className="text-sm font-semibold text-indigo-900 dark:text-indigo-200">
                  暂未配置任何上游渠道
                </div>
                <p className="text-xs text-slate-600 dark:text-slate-300">
                  请确认 <code className="rounded bg-white px-1.5 py-0.5 text-slate-800 ring-1 ring-slate-200 dark:bg-slate-900 dark:text-slate-200 dark:ring-0">mock-upstream</code> 已监听在{" "}
                  <code className="rounded bg-white px-1.5 py-0.5 text-slate-800 ring-1 ring-slate-200 dark:bg-slate-900 dark:text-slate-200 dark:ring-0">127.0.0.1:19090</code>，点击右侧按钮一键初始化主备容灾渠道（OpenAI 主 + Anthropic 备）及测试 API 密钥。
                </p>
              </div>
            </div>
            <button
              type="button"
              onClick={handleBootstrap}
              disabled={bootstrapping}
              className="inline-flex items-center gap-2 rounded-lg bg-indigo-600 px-4 py-2 text-xs font-semibold text-white shadow-sm hover:bg-indigo-500 disabled:opacity-50"
            >
              <Sparkles className="h-4 w-4" />
              {bootstrapping ? "正在初始化..." : "一键初始化演示拓扑"}
            </button>
          </div>
        )}

        {bannerMsg && (
          <div className="flex items-center justify-between rounded-xl border border-emerald-200 bg-emerald-50 px-4 py-3 text-xs text-emerald-800 dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-200">
            <span>{bannerMsg}</span>
            <Link href="/playground" className="font-semibold underline hover:text-emerald-950 dark:hover:text-white">
              前往流式演练场 →
            </Link>
          </div>
        )}

        {error && (
          <div className="rounded-xl border border-rose-200 bg-rose-50 px-4 py-3 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-300">
            {error}
          </div>
        )}

        {/* KPI Cards */}
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
          <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
            <div className="text-xs font-medium text-slate-500 dark:text-slate-400">总请求数</div>
            <div className="mt-2 flex items-baseline justify-between">
              <div className="text-2xl font-semibold text-slate-900 tabular-nums dark:text-white">
                {formatNumber(overview?.total_requests || 0)}
              </div>
              <span className="rounded-full bg-emerald-50 px-2 py-0.5 text-xs font-medium text-emerald-700 ring-1 ring-emerald-200 tabular-nums dark:bg-emerald-500/10 dark:text-emerald-300 dark:ring-0">
                {successRate}% 正常
              </span>
            </div>
            <div className="mt-1 text-xs text-slate-500 tabular-nums">
              {formatNumber(overview?.success_requests || 0)} 次成功
            </div>
          </div>

          <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
            <div className="text-xs font-medium text-slate-500 dark:text-slate-400">总消耗 Token</div>
            <div className="mt-2 text-2xl font-semibold text-slate-900 tabular-nums dark:text-white">{formatNumber(totalTokens)}</div>
            <div className="mt-1 text-xs text-slate-500 tabular-nums">
              输入 {formatNumber(overview?.total_prompt_tokens || 0)} · 输出{" "}
              {formatNumber(overview?.total_completion_tokens || 0)}
            </div>
          </div>

          <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
            <div className="text-xs font-medium text-slate-500 dark:text-slate-400">已结算消耗金额</div>
            <div className="mt-2 text-2xl font-semibold text-slate-900 tabular-nums dark:text-white">
              {formatUSD(overview?.total_cost_quota || 0)}
            </div>
            <div className="mt-1 text-xs text-slate-500 tabular-nums">
              {formatMicroQuota(overview?.total_cost_quota || 0)}
            </div>
          </div>

          <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
            <div className="text-xs font-medium text-slate-500 dark:text-slate-400">首字延迟 TTFT (P50 / P95 / P99)</div>
            <div className="mt-2 text-2xl font-semibold text-slate-900 tabular-nums dark:text-white">
              {overview ? `${overview.p50_ttft_ms} / ${overview.p95_ttft_ms} / ${overview.p99_ttft_ms} ms` : "0 ms"}
            </div>
            <div className="mt-1 text-xs text-slate-500 tabular-nums">
              均值 {(overview?.avg_ttft_ms || 0).toFixed(1)} ms
            </div>
          </div>
        </div>

        {/* Charts */}
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
            <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
              <h2 className="text-sm font-semibold text-slate-800 dark:text-slate-200">请求量与 Token 吞吐趋势</h2>
              <div className="flex items-center gap-3 text-[11px] text-slate-500 dark:text-slate-400">
                <span className="inline-flex items-center gap-1.5">
                  <span className="h-2 w-2 rounded-full bg-indigo-600 dark:bg-indigo-400" />
                  请求数
                </span>
                <span className="inline-flex items-center gap-1.5">
                  <span className="h-2 w-2 rounded-full bg-emerald-500 dark:bg-emerald-400" />
                  Token 数
                </span>
              </div>
            </div>
            <div className="h-64 w-full">
              {overview && overview.timeseries.length > 0 ? (
                <ResponsiveContainer width="100%" height="100%">
                  <AreaChart data={overview.timeseries} margin={{ top: 6, right: 6, left: -12, bottom: 0 }}>
                    <defs>
                      <linearGradient id="reqGrad" x1="0" y1="0" x2="0" y2="1">
                        <stop offset="5%" stopColor="#6366f1" stopOpacity={isDark ? 0.38 : 0.25} />
                        <stop offset="95%" stopColor="#6366f1" stopOpacity={0} />
                      </linearGradient>
                      <linearGradient id="tokGrad" x1="0" y1="0" x2="0" y2="1">
                        <stop offset="5%" stopColor="#10b981" stopOpacity={isDark ? 0.24 : 0.16} />
                        <stop offset="95%" stopColor="#10b981" stopOpacity={0} />
                      </linearGradient>
                    </defs>
                    <CartesianGrid strokeDasharray="3 3" stroke={gridStroke} vertical={false} />
                    <XAxis dataKey="bucket" stroke={axisStroke} fontSize={11} minTickGap={24} tickLine={false} />
                    <YAxis yAxisId="left" stroke={axisStroke} fontSize={11} tickLine={false} axisLine={false} />
                    <YAxis yAxisId="right" orientation="right" stroke={axisStroke} fontSize={11} tickLine={false} axisLine={false} />
                    <Tooltip
                      contentStyle={tooltipStyle}
                      formatter={(val, name) => [formatNumber(Number(val ?? 0)), String(name ?? "")]}
                    />
                    <Area
                      yAxisId="left"
                      type="monotone"
                      dataKey="requests"
                      name="请求数"
                      stroke={isDark ? "#818cf8" : "#4f46e5"}
                      fill="url(#reqGrad)"
                      strokeWidth={2.2}
                      dot={false}
                      activeDot={{ r: 4 }}
                    />
                    <Area
                      yAxisId="right"
                      type="monotone"
                      dataKey="tokens"
                      name="Token 数"
                      stroke={isDark ? "#34d399" : "#10b981"}
                      fill="url(#tokGrad)"
                      strokeWidth={2}
                      dot={false}
                      activeDot={{ r: 4 }}
                    />
                  </AreaChart>
                </ResponsiveContainer>
              ) : (
                <div className="flex h-full items-center justify-center text-xs text-slate-500">
                  请在流式演练场发送请求以生成实时吞吐图表。
                </div>
              )}
            </div>
          </div>

          <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
            <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
              <h2 className="text-sm font-semibold text-slate-800 dark:text-slate-200">TTFT 首字延迟趋势与渠道分流占比</h2>
              <div className="flex items-center gap-3 text-[11px] text-slate-500 dark:text-slate-400">
                <span className="inline-flex items-center gap-1.5">
                  <span className="h-2 w-2 rounded-full bg-sky-500 dark:bg-sky-400" />
                  平均 TTFT
                </span>
                <span className="inline-flex items-center gap-1.5">
                  <span className="h-2 w-2 rounded-full bg-amber-500" />
                  P95 TTFT
                </span>
              </div>
            </div>
            <div className="h-52 w-full">
              {overview && overview.timeseries.length > 0 ? (
                <ResponsiveContainer width="100%" height="100%">
                  <BarChart data={overview.timeseries} margin={{ top: 6, right: 6, left: -12, bottom: 0 }} barGap={3}>
                    <CartesianGrid strokeDasharray="3 3" stroke={gridStroke} vertical={false} />
                    <XAxis dataKey="bucket" stroke={axisStroke} fontSize={11} minTickGap={24} tickLine={false} />
                    <YAxis stroke={axisStroke} fontSize={11} tickLine={false} axisLine={false} unit="ms" />
                    <Tooltip
                      contentStyle={tooltipStyle}
                      formatter={(val, name) => [`${Math.round(Number(val ?? 0))} ms`, String(name ?? "")]}
                    />
                    <Bar
                      dataKey="avg_ttft_ms"
                      name="平均 TTFT"
                      fill={isDark ? "#38bdf8" : "#0ea5e9"}
                      radius={[4, 4, 0, 0]}
                      maxBarSize={14}
                    />
                    <Bar
                      dataKey="p95_ttft_ms"
                      name="P95 TTFT"
                      fill="#f59e0b"
                      radius={[4, 4, 0, 0]}
                      maxBarSize={14}
                    />
                  </BarChart>
                </ResponsiveContainer>
              ) : (
                <div className="flex h-full items-center justify-center text-xs text-slate-500">
                  暂无首字延迟采样数据。
                </div>
              )}
            </div>
            <div className="mt-3 flex flex-wrap gap-2 border-t border-slate-200 pt-3 dark:border-slate-800/80">
              {(overview?.channel_distribution || []).map((ch) => (
                <div
                  key={ch.channel_id}
                  className="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 bg-slate-50 px-2.5 py-1 text-xs text-slate-700 tabular-nums dark:border-slate-800 dark:bg-[#090d16] dark:text-slate-300"
                >
                  <Zap className="h-3 w-3 text-indigo-500 dark:text-indigo-400" />
                  渠道 #{ch.channel_id} ({ch.provider_type}): {ch.requests} 次 · {formatNumber(ch.tokens)} tok
                </div>
              ))}
            </div>
          </div>
        </div>

        {/* Recent Usage Audit Logs */}
        <div className="rounded-xl border border-slate-200 bg-white shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
          <div className="flex items-center justify-between border-b border-slate-200 px-4 py-3 dark:border-slate-800/80">
            <h2 className="text-sm font-semibold text-slate-800 dark:text-slate-200">最近请求审计日志</h2>
            <span className="text-xs text-slate-500">最新 20 条已结算流水</span>
          </div>
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-slate-200 bg-slate-50/70 text-slate-500 dark:border-slate-800/80 dark:bg-transparent dark:text-slate-400">
                <tr>
                  <th className="px-4 py-2.5 font-medium">时间</th>
                  <th className="px-4 py-2.5 font-medium">请求 ID</th>
                  <th className="px-4 py-2.5 font-medium">命中渠道</th>
                  <th className="px-4 py-2.5 font-medium">请求模型</th>
                  <th className="px-4 py-2.5 font-medium">Token (输入/输出)</th>
                  <th className="px-4 py-2.5 font-medium">TTFT / 总耗时</th>
                  <th className="px-4 py-2.5 font-medium">故障转移</th>
                  <th className="px-4 py-2.5 font-medium">状态</th>
                  <th className="px-4 py-2.5 text-right font-medium">结算额度</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-200 tabular-nums dark:divide-slate-800/60">
                {logs.length === 0 ? (
                  <tr>
                    <td colSpan={9} className="px-4 py-8 text-center text-slate-500">
                      暂无请求审计记录。
                    </td>
                  </tr>
                ) : (
                  logs.map((row) => (
                    <tr key={row.request_id} className="hover:bg-slate-50 dark:hover:bg-slate-800/30">
                      <td className="px-4 py-2.5 text-slate-500 dark:text-slate-400">{formatTime(row.created_at)}</td>
                      <td className="px-4 py-2.5 font-mono text-[11px] text-slate-700 dark:text-slate-300">
                        {row.request_id.slice(0, 14)}...
                      </td>
                      <td className="px-4 py-2.5 text-slate-700 dark:text-slate-300">
                        #{row.channel_id} ({row.provider_type || "-"})
                      </td>
                      <td className="px-4 py-2.5 font-medium text-slate-800 dark:text-slate-200">{row.requested_model}</td>
                      <td className="px-4 py-2.5 text-slate-700 dark:text-slate-300">
                        {row.prompt_tokens} / {row.completion_tokens}
                      </td>
                      <td className="px-4 py-2.5 text-slate-700 dark:text-slate-300">
                        {row.ttft_ms}ms / {row.total_latency_ms}ms
                      </td>
                      <td className="px-4 py-2.5">
                        {row.retry_count > 0 ? (
                          <span className="rounded bg-amber-50 px-1.5 py-0.5 text-amber-700 ring-1 ring-amber-200 dark:bg-amber-500/15 dark:text-amber-300 dark:ring-0">
                            {row.retry_count} 次重试切换
                          </span>
                        ) : (
                          <span className="text-slate-400 dark:text-slate-500">0</span>
                        )}
                      </td>
                      <td className="px-4 py-2.5">
                        <span
                          className={`rounded px-1.5 py-0.5 font-medium ${
                            row.status_code >= 200 && row.status_code < 300
                              ? "bg-emerald-50 text-emerald-700 ring-1 ring-emerald-200 dark:bg-emerald-500/15 dark:text-emerald-300 dark:ring-0"
                              : "bg-rose-50 text-rose-700 ring-1 ring-rose-200 dark:bg-rose-500/15 dark:text-rose-300 dark:ring-0"
                          }`}
                        >
                          {row.status_code} · {row.finish_status}
                        </span>
                      </td>
                      <td className="px-4 py-2.5 text-right font-medium text-slate-800 dark:text-slate-200">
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
