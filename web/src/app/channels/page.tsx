"use client";

import { useCallback, useEffect, useState } from "react";
import { Coins, Pause, Play, Plus, RotateCcw, Trash2, X } from "lucide-react";

import { AppShell } from "@/components/AppShell";
import { BreakerBadge } from "@/components/BreakerBadge";
import {
  createChannel,
  deleteChannel,
  deleteModelPricing,
  listChannelRuntimeStats,
  listChannels,
  listModelPricings,
  resetChannelBreaker,
  updateChannel,
  upsertModelPricing,
} from "@/lib/api";
import { formatMicroQuota } from "@/lib/format";
import type { Channel, ChannelRuntimeStat, ModelPricing } from "@/lib/types";

interface ChannelModalState {
  open: boolean;
  editingId: number | null;
  name: string;
  provider_type: string;
  base_url: string;
  api_key: string;
  modelsText: string;
  tierGroupsText: string;
  priority: number;
  weight: number;
}

const EMPTY_MODAL: ChannelModalState = {
  open: false,
  editingId: null,
  name: "",
  provider_type: "openai",
  base_url: "http://127.0.0.1:19090",
  api_key: "",
  modelsText: "gpt-4o, gpt-4o-mini",
  tierGroupsText: "default, vip, enterprise",
  priority: 10,
  weight: 100,
};

interface PricingModalState {
  open: boolean;
  model: string;
  model_type: string;
  input_micro_per_1k: number;
  output_micro_per_1k: number;
  cached_input_micro_1k: number;
  per_call_micro: number;
}

const EMPTY_PRICING_MODAL: PricingModalState = {
  open: false,
  model: "",
  model_type: "chat",
  input_micro_per_1k: 500,
  output_micro_per_1k: 1500,
  cached_input_micro_1k: 250,
  per_call_micro: 0,
};

export default function ChannelsPage() {
  const [activeTab, setActiveTab] = useState<"channels" | "pricings">("channels");
  const [channels, setChannels] = useState<Channel[]>([]);
  const [statsMap, setStatsMap] = useState<Record<number, ChannelRuntimeStat>>({});
  const [pricings, setPricings] = useState<ModelPricing[]>([]);
  const [autoPoll, setAutoPoll] = useState(true);
  const [modal, setModal] = useState<ChannelModalState>(EMPTY_MODAL);
  const [pricingModal, setPricingModal] = useState<PricingModalState>(EMPTY_PRICING_MODAL);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  const loadAll = useCallback(async () => {
    try {
      const [chs, rt, prs] = await Promise.all([
        listChannels(),
        listChannelRuntimeStats(),
        listModelPricings(),
      ]);
      setChannels(chs);
      const map: Record<number, ChannelRuntimeStat> = {};
      for (const s of rt) map[s.channel_id] = s;
      setStatsMap(map);
      setPricings(prs);
      setError("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "加载渠道与计费数据失败");
    }
  }, []);

  useEffect(() => {
    void loadAll();
    if (!autoPoll) return;
    const timer = setInterval(() => void loadAll(), 3000);
    return () => clearInterval(timer);
  }, [loadAll, autoPoll]);

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    setError("");
    try {
      const models = modal.modelsText
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);
      const tierGroups = modal.tierGroupsText
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);

      if (modal.editingId === null) {
        await createChannel({
          name: modal.name,
          provider_type: modal.provider_type,
          base_url: modal.base_url,
          api_key: modal.api_key || "sk-mock",
          models,
          tier_groups: tierGroups,
          priority: Number(modal.priority),
          weight: Number(modal.weight),
        });
      } else {
        await updateChannel(modal.editingId, {
          name: modal.name,
          provider_type: modal.provider_type,
          base_url: modal.base_url,
          ...(modal.api_key.trim() ? { api_key: modal.api_key.trim() } : {}),
          models,
          tier_groups: tierGroups,
          priority: Number(modal.priority),
          weight: Number(modal.weight),
        });
      }
      setModal(EMPTY_MODAL);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "保存渠道失败");
    } finally {
      setSaving(false);
    }
  };

  const handleSavePricing = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    setError("");
    try {
      await upsertModelPricing({
        model: pricingModal.model.trim(),
        model_type: pricingModal.model_type,
        input_micro_per_1k: Number(pricingModal.input_micro_per_1k),
        output_micro_per_1k: Number(pricingModal.output_micro_per_1k),
        cached_input_micro_1k: Number(pricingModal.cached_input_micro_1k),
        per_call_micro: Number(pricingModal.per_call_micro),
        status: 1,
      });
      setPricingModal(EMPTY_PRICING_MODAL);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "保存模型定价失败");
    } finally {
      setSaving(false);
    }
  };

  const handleResetBreaker = async (id: number) => {
    try {
      await resetChannelBreaker(id);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "复位熔断器失败");
    }
  };

  const handleToggleEnable = async (ch: Channel) => {
    try {
      await updateChannel(ch.id, { status: ch.status === 1 ? 2 : 1 });
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "切换渠道状态失败");
    }
  };

  const handleDelete = async (id: number) => {
    try {
      await deleteChannel(id);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "删除渠道失败");
    }
  };

  const statList = Object.values(statsMap);
  const clusterSynced = statList.some((s) => s.cluster_synced);
  const healthyCount = statList.filter((s) => s.breaker_state === "closed").length;
  const coolingCount = statList.filter((s) => s.breaker_state === "cooling_429").length;
  const openCount = statList.filter((s) => s.breaker_state === "open" || s.breaker_state === "half_open").length;
  const hardCount = statList.filter((s) => s.breaker_state === "hard_tripped").length;

  return (
    <AppShell>
      <div className="space-y-6">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div>
            <div className="flex flex-wrap items-center gap-2.5">
              <h1 className="text-2xl font-semibold tracking-tight text-slate-900 dark:text-white">
                上游渠道、熔断与动态计费目录
              </h1>
              {clusterSynced && (
                <span className="inline-flex items-center gap-1.5 rounded-full border border-emerald-200 bg-emerald-50 px-2.5 py-0.5 text-[11px] font-medium text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-300">
                  <span className="h-1.5 w-1.5 rounded-full bg-emerald-500 dark:bg-emerald-400" />
                  Redis 集群熔断同步
                </span>
              )}
            </div>
            <p className="text-sm text-slate-500 dark:text-slate-400">
              实时 Peak-EWMA 延迟评分、P2C 负载均衡、L1/L2/L3 熔断状态与可热更新模型定价表
            </p>
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => setAutoPoll((p) => !p)}
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 py-2 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-800 dark:bg-[#0f1624] dark:text-slate-300 dark:hover:bg-slate-800"
            >
              {autoPoll ? <Pause className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" /> : <Play className="h-3.5 w-3.5" />}
              {autoPoll ? "3秒自动刷新中" : "已暂停刷新"}
            </button>
            {activeTab === "channels" ? (
              <button
                type="button"
                onClick={() => setModal({ ...EMPTY_MODAL, open: true })}
                className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 py-2 text-xs font-semibold text-white shadow-sm hover:bg-indigo-500"
              >
                <Plus className="h-4 w-4" />
                新增渠道
              </button>
            ) : (
              <button
                type="button"
                onClick={() => setPricingModal({ ...EMPTY_PRICING_MODAL, open: true })}
                className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 py-2 text-xs font-semibold text-white shadow-sm hover:bg-indigo-500"
              >
                <Coins className="h-4 w-4" />
                新增 / 编辑模型定价
              </button>
            )}
          </div>
        </div>

        {/* View Switcher Tabs */}
        <div className="inline-flex rounded-xl border border-slate-200 bg-white p-1 text-xs shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
          <button
            type="button"
            onClick={() => setActiveTab("channels")}
            className={`rounded-lg px-4 py-1.5 font-medium transition ${
              activeTab === "channels" ? "bg-indigo-600 text-white" : "text-slate-600 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-200"
            }`}
          >
            上游渠道与熔断器 ({channels.length})
          </button>
          <button
            type="button"
            onClick={() => setActiveTab("pricings")}
            className={`rounded-lg px-4 py-1.5 font-medium transition ${
              activeTab === "pricings" ? "bg-indigo-600 text-white" : "text-slate-600 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-200"
            }`}
          >
            模型计费目录 ({pricings.length})
          </button>
        </div>

        {error && (
          <div className="rounded-xl border border-rose-200 bg-rose-50 px-4 py-3 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-300">
            {error}
          </div>
        )}

        {activeTab === "channels" ? (
          <>
            {/* Summary Pills */}
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
              <div className="rounded-xl border border-slate-200 bg-white p-3.5 shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
                <div className="text-xs text-slate-500 dark:text-slate-400">正常闭合 (健康)</div>
                <div className="mt-1 text-xl font-semibold text-emerald-600 tabular-nums dark:text-emerald-300">{healthyCount}</div>
              </div>
              <div className="rounded-xl border border-slate-200 bg-white p-3.5 shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
                <div className="text-xs text-slate-500 dark:text-slate-400">L2 限流冷却 (429)</div>
                <div className="mt-1 text-xl font-semibold text-amber-600 tabular-nums dark:text-amber-300">{coolingCount}</div>
              </div>
              <div className="rounded-xl border border-slate-200 bg-white p-3.5 shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
                <div className="text-xs text-slate-500 dark:text-slate-400">L3 熔断 / 半开探测</div>
                <div className="mt-1 text-xl font-semibold text-orange-600 tabular-nums dark:text-orange-300">{openCount}</div>
              </div>
              <div className="rounded-xl border border-slate-200 bg-white p-3.5 shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
                <div className="text-xs text-slate-500 dark:text-slate-400">L1 硬熔断摘除</div>
                <div className="mt-1 text-xl font-semibold text-rose-600 tabular-nums dark:text-rose-300">{hardCount}</div>
              </div>
            </div>

            <div className="overflow-x-auto rounded-xl border border-slate-200 bg-white shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
              <table className="w-full text-left text-xs">
                <thead className="border-b border-slate-200 bg-slate-50/70 text-slate-500 dark:border-slate-800/80 dark:bg-transparent dark:text-slate-400">
                  <tr>
                    <th className="px-4 py-3 font-medium">渠道信息</th>
                    <th className="px-4 py-3 font-medium">支持模型与端点</th>
                    <th className="px-4 py-3 font-medium">优先级 / 权重</th>
                    <th className="px-4 py-3 font-medium">活跃并发</th>
                    <th className="px-4 py-3 font-medium">EWMA 首字/逐字</th>
                    <th className="px-4 py-3 font-medium">P2C 路由代价</th>
                    <th className="px-4 py-3 font-medium">熔断状态</th>
                    <th className="px-4 py-3 text-right font-medium">操作</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-200 tabular-nums dark:divide-slate-800/60">
                  {channels.length === 0 ? (
                    <tr>
                      <td colSpan={8} className="px-4 py-10 text-center text-slate-500">
                        暂无上游渠道，请点击右上角新增渠道，或在可观测大盘一键初始化演示拓扑。
                      </td>
                    </tr>
                  ) : (
                    channels.map((ch) => {
                      const st = statsMap[ch.id];
                      return (
                        <tr key={ch.id} className="hover:bg-slate-50 dark:hover:bg-slate-800/30">
                          <td className="px-4 py-3">
                            <div className="font-semibold text-slate-900 dark:text-white">
                              #{ch.id} {ch.name}
                            </div>
                            <div className="mt-0.5 text-[11px] uppercase tracking-wider text-indigo-600 dark:text-indigo-300">
                              {ch.provider_type}
                            </div>
                          </td>
                          <td className="px-4 py-3">
                            <div className="flex flex-wrap gap-1">
                              {ch.models.map((m) => (
                                <span key={m} className="rounded bg-slate-100 px-1.5 py-0.5 text-[11px] text-slate-700 ring-1 ring-slate-200/70 dark:bg-slate-800 dark:text-slate-200 dark:ring-0">
                                  {m}
                                </span>
                              ))}
                            </div>
                            <div className="mt-1 font-mono text-[11px] text-slate-500">{ch.base_url}</div>
                          </td>
                          <td className="px-4 py-3 text-slate-700 dark:text-slate-300">
                            P{ch.priority} / W{ch.weight}
                          </td>
                          <td className="px-4 py-3 font-medium text-slate-800 dark:text-slate-200">{st ? st.inflight : 0}</td>
                          <td className="px-4 py-3 text-slate-700 dark:text-slate-300">
                            {st ? `${st.ewma_ttft_ms.toFixed(0)}ms / ${st.ewma_tpot_ms.toFixed(1)}ms` : "-"}
                          </td>
                          <td className="px-4 py-3 font-mono text-slate-800 dark:text-slate-200">
                            {st ? st.cost_score.toFixed(2) : "-"}
                          </td>
                          <td className="px-4 py-3">
                            <BreakerBadge
                              state={st?.breaker_state || (ch.status === 1 ? "closed" : "disabled")}
                              cooldownRemainingMs={st?.cooldown_remaining_ms}
                            />
                            {(st?.trip_reason || ch.trip_reason) && (
                              <div className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">
                                {st?.trip_reason || ch.trip_reason}
                              </div>
                            )}
                          </td>
                          <td className="px-4 py-3 text-right">
                            <div className="inline-flex items-center gap-1.5">
                              <button
                                type="button"
                                onClick={() => void handleResetBreaker(ch.id)}
                                title="复位熔断器"
                                className="inline-flex items-center gap-1 rounded border border-slate-200 bg-slate-50 px-2 py-1 text-[11px] text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800/80 dark:text-slate-200 dark:hover:bg-slate-700"
                              >
                                <RotateCcw className="h-3 w-3" />
                                复位
                              </button>
                              <button
                                type="button"
                                onClick={() => void handleToggleEnable(ch)}
                                className="rounded border border-slate-200 px-2 py-1 text-[11px] text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                              >
                                {ch.status === 1 ? "停用" : "启用"}
                              </button>
                              <button
                                type="button"
                                onClick={() =>
                                  setModal({
                                    open: true,
                                    editingId: ch.id,
                                    name: ch.name,
                                    provider_type: ch.provider_type,
                                    base_url: ch.base_url,
                                    api_key: "",
                                    modelsText: ch.models.join(", "),
                                    tierGroupsText: (ch.tier_groups || ["default"]).join(", "),
                                    priority: ch.priority,
                                    weight: ch.weight,
                                  })
                                }
                                className="rounded border border-slate-200 px-2 py-1 text-[11px] text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                              >
                                编辑
                              </button>
                              <button
                                type="button"
                                onClick={() => void handleDelete(ch.id)}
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
          </>
        ) : (
          <div className="overflow-x-auto rounded-xl border border-slate-200 bg-white shadow-sm dark:border-slate-800/80 dark:bg-[#0f1624] dark:shadow-none">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-slate-200 bg-slate-50/70 text-slate-500 dark:border-slate-800/80 dark:bg-transparent dark:text-slate-400">
                <tr>
                  <th className="px-4 py-3 font-medium">模型标识</th>
                  <th className="px-4 py-3 font-medium">类型</th>
                  <th className="px-4 py-3 font-medium">输入单价 (/1K 单位)</th>
                  <th className="px-4 py-3 font-medium">输出单价 (/1K Tok)</th>
                  <th className="px-4 py-3 font-medium">缓存命中 (/1K Tok)</th>
                  <th className="px-4 py-3 font-medium">按次/按张基础费</th>
                  <th className="px-4 py-3 text-right font-medium">操作</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-200 tabular-nums dark:divide-slate-800/60">
                {pricings.map((p) => (
                  <tr key={p.id} className="hover:bg-slate-50 dark:hover:bg-slate-800/30">
                    <td className="px-4 py-3 font-mono font-semibold text-slate-900 dark:text-white">{p.model}</td>
                    <td className="px-4 py-3">
                      <span className="rounded bg-indigo-50 px-2 py-0.5 text-[11px] font-medium text-indigo-700 ring-1 ring-indigo-200 dark:bg-indigo-500/15 dark:text-indigo-300 dark:ring-0">
                        {p.model_type}
                      </span>
                    </td>
                    <td className="px-4 py-3 text-slate-800 dark:text-slate-200">{formatMicroQuota(p.input_micro_per_1k)}</td>
                    <td className="px-4 py-3 text-slate-800 dark:text-slate-200">{formatMicroQuota(p.output_micro_per_1k)}</td>
                    <td className="px-4 py-3 text-emerald-700 dark:text-emerald-300">{formatMicroQuota(p.cached_input_micro_1k)}</td>
                    <td className="px-4 py-3 text-slate-700 dark:text-slate-300">{formatMicroQuota(p.per_call_micro)}</td>
                    <td className="px-4 py-3 text-right">
                      <div className="inline-flex items-center gap-1.5">
                        <button
                          type="button"
                          onClick={() =>
                            setPricingModal({
                              open: true,
                              model: p.model,
                              model_type: p.model_type,
                              input_micro_per_1k: p.input_micro_per_1k,
                              output_micro_per_1k: p.output_micro_per_1k,
                              cached_input_micro_1k: p.cached_input_micro_1k,
                              per_call_micro: p.per_call_micro,
                            })
                          }
                          className="rounded border border-slate-200 px-2 py-1 text-[11px] text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                        >
                          编辑
                        </button>
                        <button
                          type="button"
                          onClick={async () => {
                            await deleteModelPricing(p.id);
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
        )}
      </div>

      {/* Add / Edit Channel Modal */}
      {modal.open && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 px-4 backdrop-blur-xs dark:bg-black/70">
          <div className="w-full max-w-lg rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-700 dark:bg-[#0f1624]">
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-lg font-semibold text-slate-900 dark:text-white">
                {modal.editingId ? `编辑上游渠道 #${modal.editingId}` : "新增上游渠道"}
              </h2>
              <button type="button" onClick={() => setModal(EMPTY_MODAL)} className="text-slate-400 hover:text-slate-700 dark:hover:text-white">
                <X className="h-5 w-5" />
              </button>
            </div>
            <form onSubmit={handleSave} className="space-y-3.5 text-xs">
              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">渠道名称</label>
                  <input
                    required
                    value={modal.name}
                    onChange={(e) => setModal({ ...modal, name: e.target.value })}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">协议类型</label>
                  <select
                    value={modal.provider_type}
                    onChange={(e) => setModal({ ...modal, provider_type: e.target.value })}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                  >
                    <option value="openai">openai</option>
                    <option value="anthropic">anthropic</option>
                    <option value="mock">mock</option>
                  </select>
                </div>
              </div>
              <div>
                <label className="mb-1 block text-slate-700 dark:text-slate-300">接口地址 (Base URL)</label>
                <input
                  required
                  value={modal.base_url}
                  onChange={(e) => setModal({ ...modal, base_url: e.target.value })}
                  className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                />
              </div>
              <div>
                <label className="mb-1 block text-slate-700 dark:text-slate-300">
                  上游 API 密钥 {modal.editingId ? "（留空则保持原密钥不变）" : ""}
                </label>
                <input
                  type="password"
                  value={modal.api_key}
                  onChange={(e) => setModal({ ...modal, api_key: e.target.value })}
                  placeholder="sk-..."
                  className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                />
              </div>
              <div>
                <label className="mb-1 block text-slate-700 dark:text-slate-300">支持模型（英文逗号分隔）</label>
                <input
                  required
                  value={modal.modelsText}
                  onChange={(e) => setModal({ ...modal, modelsText: e.target.value })}
                  className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                />
              </div>
              <div className="grid grid-cols-3 gap-3">
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">开放租户分组</label>
                  <input
                    value={modal.tierGroupsText}
                    onChange={(e) => setModal({ ...modal, tierGroupsText: e.target.value })}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">优先级</label>
                  <input
                    type="number"
                    value={modal.priority}
                    onChange={(e) => setModal({ ...modal, priority: Number(e.target.value) })}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">权重</label>
                  <input
                    type="number"
                    value={modal.weight}
                    onChange={(e) => setModal({ ...modal, weight: Number(e.target.value) })}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                  />
                </div>
              </div>
              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setModal(EMPTY_MODAL)}
                  className="rounded-lg border border-slate-200 px-4 py-2 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                >
                  取消
                </button>
                <button
                  type="submit"
                  disabled={saving}
                  className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
                >
                  {saving ? "保存中..." : "保存渠道"}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Upsert Pricing Modal */}
      {pricingModal.open && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 px-4 backdrop-blur-xs dark:bg-black/70">
          <div className="w-full max-w-md rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-700 dark:bg-[#0f1624]">
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-lg font-semibold text-slate-900 dark:text-white">配置模型动态计费单价</h2>
              <button
                type="button"
                onClick={() => setPricingModal(EMPTY_PRICING_MODAL)}
                className="text-slate-400 hover:text-slate-700 dark:hover:text-white"
              >
                <X className="h-5 w-5" />
              </button>
            </div>
            <form onSubmit={handleSavePricing} className="space-y-3 text-xs">
              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">模型标识</label>
                  <input
                    required
                    value={pricingModal.model}
                    onChange={(e) => setPricingModal({ ...pricingModal, model: e.target.value })}
                    placeholder="例如 qwen-max"
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 font-mono text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">模型类型</label>
                  <select
                    value={pricingModal.model_type}
                    onChange={(e) => setPricingModal({ ...pricingModal, model_type: e.target.value })}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  >
                    <option value="chat">chat (文本对话按千Token)</option>
                    <option value="embedding">embedding (向量化按千Token)</option>
                    <option value="rerank">rerank (重排序按千Token)</option>
                    <option value="image">image (文生图按张/per_call_micro)</option>
                    <option value="audio_tts">audio_tts (语音合成按千字符)</option>
                    <option value="audio_stt">audio_stt (语音识别按千秒)</option>
                  </select>
                </div>
              </div>
              <div className="rounded-lg border border-slate-200 bg-slate-50 px-3 py-2 text-[11px] text-slate-600 dark:border-slate-800 dark:bg-[#090d16] dark:text-slate-400">
                计费口径提示：<code className="font-mono text-slate-900 dark:text-slate-200">image</code> 读取「按次固定费」作为标准图单价（高清 HD ×2.0）；
                <code className="font-mono text-slate-900 dark:text-slate-200">audio_tts</code> 将「输入单价」作为每千字符单价；
                <code className="font-mono text-slate-900 dark:text-slate-200">audio_stt</code> 将「输入单价」作为每千秒音频单价（如 50,000 = 50 mq/秒）。
              </div>
              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">输入单价 (mq / 1K 单位)</label>
                  <input
                    type="number"
                    value={pricingModal.input_micro_per_1k}
                    onChange={(e) => setPricingModal({ ...pricingModal, input_micro_per_1k: Number(e.target.value) })}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">输出单价 (mq / 1K Tok)</label>
                  <input
                    type="number"
                    value={pricingModal.output_micro_per_1k}
                    onChange={(e) => setPricingModal({ ...pricingModal, output_micro_per_1k: Number(e.target.value) })}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
              </div>
              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">缓存命中输入 (mq / 1K)</label>
                  <input
                    type="number"
                    value={pricingModal.cached_input_micro_1k}
                    onChange={(e) =>
                      setPricingModal({ ...pricingModal, cached_input_micro_1k: Number(e.target.value) })
                    }
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">按次/按张固定费 (mq)</label>
                  <input
                    type="number"
                    value={pricingModal.per_call_micro}
                    onChange={(e) => setPricingModal({ ...pricingModal, per_call_micro: Number(e.target.value) })}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
              </div>
              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setPricingModal(EMPTY_PRICING_MODAL)}
                  className="rounded-lg border border-slate-200 px-4 py-2 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                >
                  取消
                </button>
                <button
                  type="submit"
                  disabled={saving}
                  className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
                >
                  {saving ? "保存中..." : "保存并热更新"}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </AppShell>
  );
}
