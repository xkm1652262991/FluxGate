"use client";

import { useCallback, useEffect, useState } from "react";
import { Activity, BellRing, Plus, RefreshCw, Send, ShieldAlert, Trash2, X } from "lucide-react";

import { AppShell } from "@/components/AppShell";
import {
  deleteAlertRule,
  evaluateAlertsNow,
  fetchRawPrometheusMetrics,
  listAlertEvents,
  listAlertRules,
  saveAlertRule,
  testAlertRule,
} from "@/lib/api";
import { formatDateTime } from "@/lib/format";
import type { AlertEvent, AlertRule } from "@/lib/types";

function ruleTypeLabel(rt: string): string {
  switch (rt) {
    case "breaker_open":
      return "渠道熔断 / 429 隔离";
    case "error_rate":
      return "全局 5xx 异常率 (%)";
    case "budget_threshold":
      return "租户额度 / 预算占比 (%)";
    default:
      return rt;
  }
}

function webhookLabel(wt: string): string {
  switch (wt) {
    case "feishu":
      return "飞书机器人";
    case "dingtalk":
      return "钉钉机器人";
    case "wecom":
      return "企业微信";
    default:
      return "通用 Webhook";
  }
}

interface RuleModalState {
  open: boolean;
  id?: number;
  name: string;
  rule_type: "breaker_open" | "error_rate" | "budget_threshold";
  threshold_value: number;
  cooldown_sec: number;
  webhook_type: "feishu" | "dingtalk" | "wecom" | "generic";
  webhook_url: string;
  enabled: boolean;
}

const EMPTY_RULE_MODAL: RuleModalState = {
  open: false,
  name: "",
  rule_type: "breaker_open",
  threshold_value: 1,
  cooldown_sec: 300,
  webhook_type: "feishu",
  webhook_url: "",
  enabled: true,
};

export default function AlertsPage() {
  const [rules, setRules] = useState<AlertRule[]>([]);
  const [events, setEvents] = useState<AlertEvent[]>([]);
  const [modal, setModal] = useState<RuleModalState>(EMPTY_RULE_MODAL);
  const [showMetrics, setShowMetrics] = useState(false);
  const [metricsText, setMetricsText] = useState("");
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const loadAll = useCallback(async () => {
    try {
      const [rs, evs] = await Promise.all([listAlertRules(), listAlertEvents(100)]);
      setRules(rs);
      setEvents(evs);
      setError("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "加载监控告警数据失败");
    }
  }, []);

  useEffect(() => {
    void loadAll();
    const timer = setInterval(() => void loadAll(), 10000);
    return () => clearInterval(timer);
  }, [loadAll]);

  const loadMetricsPreview = async () => {
    try {
      const raw = await fetchRawPrometheusMetrics();
      setMetricsText(raw);
    } catch (err) {
      setError(err instanceof Error ? err.message : "拉取 Prometheus /metrics 失败");
    }
  };

  const handleEvaluateNow = async () => {
    setBusy(true);
    setNotice("");
    try {
      const res = await evaluateAlertsNow();
      setNotice(res.count > 0 ? `巡检完成，新触发 ${res.count} 条告警！` : "巡检完成：当前无新增触发规则（或处于冷却去重期）。");
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "立即巡检失败");
    } finally {
      setBusy(false);
    }
  };

  const handleSaveRule = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try {
      await saveAlertRule({
        id: modal.id,
        name: modal.name,
        rule_type: modal.rule_type,
        threshold_value: Number(modal.threshold_value),
        cooldown_sec: Number(modal.cooldown_sec),
        webhook_type: modal.webhook_type,
        webhook_url: modal.webhook_url,
        enabled: modal.enabled,
      });
      setModal(EMPTY_RULE_MODAL);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "保存告警规则失败");
    } finally {
      setBusy(false);
    }
  };

  const handleTestWebhook = async (rule: AlertRule) => {
    setBusy(true);
    setNotice("");
    try {
      const ev = await testAlertRule(rule.id);
      setNotice(
        ev.webhook_status === "sent"
          ? `测试告警推送成功！(${rule.name})`
          : ev.webhook_status === "skipped"
            ? `已记录测试事件，规则「${rule.name}」未填写 Webhook URL 故仅展示在控制台。`
            : `Webhook 推送失败：${ev.webhook_error}`,
      );
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "测试推送失败");
    } finally {
      setBusy(false);
    }
  };

  const enabledRules = rules.filter((r) => r.enabled).length;
  const criticalCount = events.filter((e) => e.severity === "critical").length;

  return (
    <AppShell>
      <div className="space-y-6">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div>
            <h1 className="flex items-center gap-2 text-2xl font-semibold tracking-tight text-slate-900 dark:text-white">
              <BellRing className="h-6 w-6 text-indigo-600 dark:text-indigo-400" />
              Prometheus 指标与主动告警中心
            </h1>
            <p className="text-sm text-slate-500 dark:text-slate-400">
              内置熔断/错误率/预算预警巡检（带冷却防风暴去重）、飞书/钉钉/企业微信 Webhook 推送与 /metrics 暴露
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => {
                const next = !showMetrics;
                setShowMetrics(next);
                if (next) void loadMetricsPreview();
              }}
              className="inline-flex items-center gap-1.5 rounded-lg border border-cyan-200 bg-cyan-50 px-3 py-2 text-xs font-medium text-cyan-800 hover:bg-cyan-100 dark:border-cyan-500/40 dark:bg-cyan-500/10 dark:text-cyan-200 dark:hover:bg-cyan-500/20"
            >
              <Activity className="h-3.5 w-3.5" />
              {showMetrics ? "收起 /metrics 预览" : "Prometheus /metrics 接入"}
            </button>
            <button
              type="button"
              disabled={busy}
              onClick={() => void handleEvaluateNow()}
              className="inline-flex items-center gap-1.5 rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-xs font-semibold text-amber-800 hover:bg-amber-100 disabled:opacity-50 dark:border-amber-500/40 dark:bg-amber-500/15 dark:text-amber-200 dark:hover:bg-amber-500/25"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${busy ? "animate-spin" : ""}`} />
              立即巡检评估
            </button>
            <button
              type="button"
              onClick={() => setModal({ ...EMPTY_RULE_MODAL, open: true })}
              className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 py-2 text-xs font-semibold text-white shadow-sm hover:bg-indigo-500"
            >
              <Plus className="h-4 w-4" />
              新建告警规则
            </button>
          </div>
        </div>

        {/* Summary KPI Cards */}
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-4">
          <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
            <div className="text-xs text-slate-500 dark:text-slate-400">已启用规则 / 总规则</div>
            <div className="mt-1.5 text-2xl font-semibold text-slate-900 tabular-nums dark:text-white">
              {enabledRules} / {rules.length}
            </div>
          </div>
          <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
            <div className="text-xs text-slate-500 dark:text-slate-400">累计告警事件数</div>
            <div className="mt-1.5 text-2xl font-semibold text-indigo-600 tabular-nums dark:text-indigo-300">{events.length}</div>
          </div>
          <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
            <div className="text-xs text-slate-500 dark:text-slate-400">严重告警 (Critical)</div>
            <div className="mt-1.5 text-2xl font-semibold text-rose-600 tabular-nums dark:text-rose-300">{criticalCount}</div>
          </div>
          <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
            <div className="text-xs text-slate-500 dark:text-slate-400">Prometheus 抓取端点</div>
            <div className="mt-1.5 font-mono text-sm font-semibold text-emerald-700 dark:text-emerald-300">GET /metrics</div>
            <div className="mt-0.5 text-[11px] text-slate-500">15 秒巡检周期 · 冷却去重</div>
          </div>
        </div>

        {notice && (
          <div className="rounded-xl border border-emerald-200 bg-emerald-50 px-4 py-3 text-xs text-emerald-800 dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-200">
            {notice}
          </div>
        )}
        {error && (
          <div className="rounded-xl border border-rose-200 bg-rose-50 px-4 py-3 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-300">
            {error}
          </div>
        )}

        {/* Collapsible Prometheus Metrics Panel */}
        {showMetrics && (
          <div className="space-y-3 rounded-xl border border-cyan-200 bg-cyan-50/50 p-4 text-xs dark:border-cyan-500/30 dark:bg-[#0c1322]">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="font-semibold text-cyan-900 dark:text-cyan-200">Prometheus Scrape 配置示例（prometheus.yml）</div>
              <button
                type="button"
                onClick={() => void loadMetricsPreview()}
                className="rounded border border-cyan-300 bg-white px-2.5 py-1 text-[11px] text-cyan-800 hover:bg-cyan-50 dark:border-cyan-500/30 dark:bg-transparent dark:text-cyan-200 dark:hover:bg-cyan-500/10"
              >
                重新抓取 /metrics
              </button>
            </div>
            <pre className="overflow-x-auto rounded-lg border border-slate-200 bg-white p-3 font-mono text-[11px] text-slate-800 dark:border-0 dark:bg-[#090d16] dark:text-slate-300">
              {`scrape_configs:\n  - job_name: 'fluxgate'\n    scrape_interval: 15s\n    static_configs:\n      - targets: ['127.0.0.1:8080']`}
            </pre>
            <div className="font-semibold text-slate-700 dark:text-slate-300">实时样本输出（GET http://127.0.0.1:8080/metrics）</div>
            <pre className="max-h-64 overflow-auto rounded-lg border border-slate-200 bg-white p-3 font-mono text-[11px] text-emerald-800 dark:border-0 dark:bg-[#090d16] dark:text-emerald-200/90">
              {metricsText || "加载中..."}
            </pre>
          </div>
        )}

        {/* Alert Rules Table */}
        <div className="rounded-xl border border-slate-200 bg-white shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
          <div className="flex items-center gap-2 border-b border-slate-200 px-4 py-3 text-sm font-semibold text-slate-900 dark:border-slate-800/80 dark:text-white">
            <ShieldAlert className="h-4 w-4 text-amber-500 dark:text-amber-400" />
            监控告警规则列表
          </div>
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-slate-200 bg-slate-50/70 text-slate-500 dark:border-slate-800/80 dark:bg-transparent dark:text-slate-400">
                <tr>
                  <th className="px-4 py-2.5 font-medium">规则名称</th>
                  <th className="px-4 py-2.5 font-medium">检测类型 / 触发阈值</th>
                  <th className="px-4 py-2.5 font-medium">冷却防重</th>
                  <th className="px-4 py-2.5 font-medium">通知通道与 Webhook</th>
                  <th className="px-4 py-2.5 font-medium">状态</th>
                  <th className="px-4 py-2.5 text-right font-medium">操作</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-200 tabular-nums dark:divide-slate-800/60">
                {rules.map((r) => (
                  <tr key={r.id} className="hover:bg-slate-50 dark:hover:bg-slate-800/30">
                    <td className="px-4 py-3 font-medium text-slate-900 dark:text-white">#{r.id} {r.name}</td>
                    <td className="px-4 py-3 text-slate-700 dark:text-slate-300">
                      {ruleTypeLabel(r.rule_type)} · 阈值{" "}
                      <span className="font-semibold text-amber-700 dark:text-amber-300">{r.threshold_value}</span>
                    </td>
                    <td className="px-4 py-3 text-slate-500 dark:text-slate-400">{r.cooldown_sec}s</td>
                    <td className="px-4 py-3">
                      <span className="rounded bg-slate-100 px-2 py-0.5 text-[11px] text-slate-700 dark:bg-slate-800 dark:text-slate-200">
                        {webhookLabel(r.webhook_type)}
                      </span>
                      <div className="mt-1 max-w-xs truncate font-mono text-[10px] text-slate-500">
                        {r.webhook_url || "未配置 URL（仅控制台记录事件）"}
                      </div>
                    </td>
                    <td className="px-4 py-3">
                      <button
                        type="button"
                        onClick={async () => {
                          await saveAlertRule({ ...r, enabled: !r.enabled });
                          await loadAll();
                        }}
                        className={`rounded px-2 py-0.5 font-medium ${
                          r.enabled
                            ? "bg-emerald-50 text-emerald-700 ring-1 ring-emerald-200 dark:bg-emerald-500/15 dark:text-emerald-300 dark:ring-0"
                            : "bg-slate-100 text-slate-500 dark:bg-slate-800 dark:text-slate-400"
                        }`}
                      >
                        {r.enabled ? "运行中" : "已暂停"}
                      </button>
                    </td>
                    <td className="px-4 py-3 text-right">
                      <div className="inline-flex items-center gap-1.5">
                        <button
                          type="button"
                          onClick={() => void handleTestWebhook(r)}
                          className="inline-flex items-center gap-1 rounded border border-cyan-200 bg-cyan-50 px-2 py-1 text-[11px] text-cyan-700 hover:bg-cyan-100 dark:border-cyan-500/30 dark:bg-transparent dark:text-cyan-200 dark:hover:bg-cyan-500/15"
                        >
                          <Send className="h-3 w-3" />
                          测试推送
                        </button>
                        <button
                          type="button"
                          onClick={() =>
                            setModal({
                              open: true,
                              id: r.id,
                              name: r.name,
                              rule_type: r.rule_type as RuleModalState["rule_type"],
                              threshold_value: r.threshold_value,
                              cooldown_sec: r.cooldown_sec,
                              webhook_type: r.webhook_type as RuleModalState["webhook_type"],
                              webhook_url: r.webhook_url,
                              enabled: r.enabled,
                            })
                          }
                          className="rounded border border-slate-200 px-2 py-1 text-[11px] text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                        >
                          编辑
                        </button>
                        <button
                          type="button"
                          onClick={async () => {
                            await deleteAlertRule(r.id);
                            await loadAll();
                          }}
                          className="rounded border border-rose-200 p-1 text-rose-600 hover:bg-rose-50 dark:border-rose-500/30 dark:text-rose-300 dark:hover:bg-rose-500/15"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>

        {/* Alert Event Feed */}
        <div className="rounded-xl border border-slate-200 bg-white shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
          <div className="border-b border-slate-200 px-4 py-3 text-sm font-semibold text-slate-900 dark:border-slate-800/80 dark:text-white">
            最近告警触发记录 ({events.length})
          </div>
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-slate-200 bg-slate-50/70 text-slate-500 dark:border-slate-800/80 dark:bg-transparent dark:text-slate-400">
                <tr>
                  <th className="px-4 py-2.5 font-medium">触发时间</th>
                  <th className="px-4 py-2.5 font-medium">级别</th>
                  <th className="px-4 py-2.5 font-medium">事件标题与详情</th>
                  <th className="px-4 py-2.5 font-medium">Webhook 投递</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-200 tabular-nums dark:divide-slate-800/60">
                {events.length === 0 ? (
                  <tr>
                    <td colSpan={4} className="px-4 py-8 text-center text-slate-500">
                      系统运行稳定，暂无已触发的告警记录（可点击右上角「立即巡检评估」或对某条规则点击「测试推送」）。
                    </td>
                  </tr>
                ) : (
                  events.map((ev) => (
                    <tr key={ev.id} className="hover:bg-slate-50 dark:hover:bg-slate-800/30">
                      <td className="whitespace-nowrap px-4 py-2.5 text-slate-500 dark:text-slate-400">
                        {formatDateTime(ev.created_at)}
                      </td>
                      <td className="px-4 py-2.5">
                        <span
                          className={`rounded px-2 py-0.5 font-semibold uppercase ${
                            ev.severity === "critical"
                              ? "bg-rose-50 text-rose-700 ring-1 ring-rose-200 dark:bg-rose-500/15 dark:text-rose-300 dark:ring-0"
                              : ev.severity === "warning"
                                ? "bg-amber-50 text-amber-700 ring-1 ring-amber-200 dark:bg-amber-500/15 dark:text-amber-300 dark:ring-0"
                                : "bg-cyan-50 text-cyan-700 ring-1 ring-cyan-200 dark:bg-cyan-500/15 dark:text-cyan-300 dark:ring-0"
                          }`}
                        >
                          {ev.severity}
                        </span>
                      </td>
                      <td className="px-4 py-2.5">
                        <div className="font-medium text-slate-900 dark:text-white">{ev.title}</div>
                        <div className="mt-0.5 text-slate-500 dark:text-slate-400">{ev.message}</div>
                      </td>
                      <td className="px-4 py-2.5">
                        <span
                          className={`rounded px-2 py-0.5 font-medium ${
                            ev.webhook_status === "sent"
                              ? "bg-emerald-50 text-emerald-700 ring-1 ring-emerald-200 dark:bg-emerald-500/15 dark:text-emerald-300 dark:ring-0"
                              : ev.webhook_status === "failed"
                                ? "bg-rose-50 text-rose-700 ring-1 ring-rose-200 dark:bg-rose-500/15 dark:text-rose-300 dark:ring-0"
                                : "bg-slate-100 text-slate-500 dark:bg-slate-800 dark:text-slate-400"
                          }`}
                        >
                          {ev.webhook_status === "sent"
                            ? "已送达"
                            : ev.webhook_status === "failed"
                              ? "投递失败"
                              : "未配URL跳过"}
                        </span>
                        {ev.webhook_error && (
                          <div className="mt-0.5 max-w-xs truncate font-mono text-[10px] text-rose-600 dark:text-rose-300">
                            {ev.webhook_error}
                          </div>
                        )}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </div>
      </div>

      {/* Create/Edit Rule Modal */}
      {modal.open && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 px-4 backdrop-blur-xs dark:bg-black/70">
          <div className="w-full max-w-lg rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-700 dark:bg-[#0f1624]">
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-base font-semibold text-slate-900 dark:text-white">
                {modal.id ? "编辑告警规则" : "新建监控告警规则"}
              </h2>
              <button
                type="button"
                onClick={() => setModal(EMPTY_RULE_MODAL)}
                className="text-slate-400 hover:text-slate-700 dark:hover:text-white"
              >
                <X className="h-5 w-5" />
              </button>
            </div>
            <form onSubmit={handleSaveRule} className="space-y-3 text-xs">
              <div>
                <label className="mb-1 block text-slate-700 dark:text-slate-300">规则名称</label>
                <input
                  required
                  value={modal.name}
                  onChange={(e) => setModal((m) => ({ ...m, name: e.target.value }))}
                  placeholder="例如：生产 OpenAI 渠道熔断通知"
                  className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white dark:focus:bg-[#090d16]"
                />
              </div>
              <div className="grid grid-cols-3 gap-2">
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">规则类型</label>
                  <select
                    value={modal.rule_type}
                    onChange={(e) =>
                      setModal((m) => ({ ...m, rule_type: e.target.value as RuleModalState["rule_type"] }))
                    }
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-2.5 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  >
                    <option value="breaker_open">渠道熔断隔离</option>
                    <option value="error_rate">5xx 错误率 (%)</option>
                    <option value="budget_threshold">配额/预算占比 (%)</option>
                  </select>
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">触发阈值</label>
                  <input
                    type="number"
                    value={modal.threshold_value}
                    onChange={(e) => setModal((m) => ({ ...m, threshold_value: Number(e.target.value) }))}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-2.5 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">冷却时间 (秒)</label>
                  <input
                    type="number"
                    value={modal.cooldown_sec}
                    onChange={(e) => setModal((m) => ({ ...m, cooldown_sec: Number(e.target.value) }))}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-2.5 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
              </div>
              <div className="grid grid-cols-3 gap-2">
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">Webhook 协议</label>
                  <select
                    value={modal.webhook_type}
                    onChange={(e) =>
                      setModal((m) => ({ ...m, webhook_type: e.target.value as RuleModalState["webhook_type"] }))
                    }
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-2.5 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  >
                    <option value="feishu">飞书机器人</option>
                    <option value="dingtalk">钉钉机器人</option>
                    <option value="wecom">企业微信</option>
                    <option value="generic">通用 JSON</option>
                  </select>
                </div>
                <div className="col-span-2">
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">Webhook 回调 URL（留空仅记录控制台）</label>
                  <input
                    value={modal.webhook_url}
                    onChange={(e) => setModal((m) => ({ ...m, webhook_url: e.target.value }))}
                    placeholder="https://open.feishu.cn/open-apis/bot/v2/hook/..."
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 font-mono text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
              </div>
              <label className="inline-flex items-center gap-2 pt-1 text-slate-700 dark:text-slate-300">
                <input
                  type="checkbox"
                  checked={modal.enabled}
                  onChange={(e) => setModal((m) => ({ ...m, enabled: e.target.checked }))}
                  className="rounded border-slate-300 text-indigo-600 dark:border-slate-600 dark:bg-slate-900 dark:text-indigo-500"
                />
                启用该规则自动巡检
              </label>
              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setModal(EMPTY_RULE_MODAL)}
                  className="rounded-lg border border-slate-200 px-4 py-2 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                >
                  取消
                </button>
                <button
                  type="submit"
                  disabled={busy}
                  className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500"
                >
                  保存规则
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </AppShell>
  );
}
