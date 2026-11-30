"use client";

import { useCallback, useEffect, useState } from "react";
import Link from "next/link";
import {
  ArrowRight,
  Cpu,
  ExternalLink,
  Layers,
  Link2,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Trash2,
  X,
} from "lucide-react";

import { AppShell } from "@/components/AppShell";
import {
  deleteModelPricing,
  listChannels,
  listModelsCatalog,
  updateChannel,
  upsertModelPricing,
} from "@/lib/api";
import { formatMicroQuota } from "@/lib/format";
import type { Channel, ModelCatalogItem } from "@/lib/types";
import { getVendorMeta, MODEL_TYPE_LABELS } from "@/lib/vendors";

interface ModelEditorState {
  open: boolean;
  model: string;
  model_type: string;
  display_name: string;
  provider_owner: string;
  context_window: number;
  capabilitiesText: string;
  description: string;
  input_micro_per_1k: number;
  output_micro_per_1k: number;
  cached_input_micro_1k: number;
  per_call_micro: number;
}

const EMPTY_EDITOR: ModelEditorState = {
  open: false,
  model: "",
  model_type: "chat",
  display_name: "",
  provider_owner: "",
  context_window: 128000,
  capabilitiesText: "chat, stream, tools",
  description: "",
  input_micro_per_1k: 500,
  output_micro_per_1k: 1500,
  cached_input_micro_1k: 250,
  per_call_micro: 0,
};

interface BindModalState {
  open: boolean;
  model: string;
  channelId: number;
  upstreamModel: string;
}

const EMPTY_BIND: BindModalState = {
  open: false,
  model: "",
  channelId: 0,
  upstreamModel: "",
};

const QUICK_CAP_TAGS = ["chat", "stream", "vision", "tools", "json", "reasoning", "embedding", "rerank", "image_gen"];

function breakerDotClass(channelStatus: number, breakerState: string): string {
  if (channelStatus === 2 || breakerState === "disabled") return "bg-slate-400";
  if (channelStatus === 3 || breakerState === "hard_tripped" || breakerState === "open") return "bg-rose-500";
  if (breakerState === "cooling_429" || breakerState === "half_open") return "bg-amber-500";
  return "bg-emerald-500";
}

function formatContextWindow(tokens?: number): string {
  if (!tokens || tokens <= 0) return "-";
  if (tokens >= 1000) return `${Math.round(tokens / 1000)}K`;
  return String(tokens);
}

export default function ModelsPage() {
  const [items, setItems] = useState<ModelCatalogItem[]>([]);
  const [summary, setSummary] = useState({
    total_models: 0,
    bound_models: 0,
    unbound_models: 0,
    healthy_models: 0,
    total_channels: 0,
  });
  const [channels, setChannels] = useState<Channel[]>([]);
  const [searchQ, setSearchQ] = useState("");
  const [modelType, setModelType] = useState("");
  const [vendor, setVendor] = useState("");
  const [boundFilter, setBoundFilter] = useState("");
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const [editor, setEditor] = useState<ModelEditorState>(EMPTY_EDITOR);
  const [bindModal, setBindModal] = useState<BindModalState>(EMPTY_BIND);

  const loadAll = useCallback(async () => {
    setLoading(true);
    try {
      const [cat, chs] = await Promise.all([
        listModelsCatalog({
          q: searchQ,
          model_type: modelType,
          vendor,
          bound: boundFilter,
        }),
        listChannels(),
      ]);
      setItems(cat.items || []);
      setSummary(
        cat.summary || {
          total_models: 0,
          bound_models: 0,
          unbound_models: 0,
          healthy_models: 0,
          total_channels: chs.length,
        },
      );
      setChannels(chs);
      setError("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "加载模型目录失败");
    } finally {
      setLoading(false);
    }
  }, [searchQ, modelType, vendor, boundFilter]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const openEditorForItem = (it: ModelCatalogItem) => {
    setEditor({
      open: true,
      model: it.model,
      model_type: it.model_type || "chat",
      display_name: it.display_name || it.model,
      provider_owner: it.provider_owner || "",
      context_window: it.context_window || 0,
      capabilitiesText: (it.capabilities || []).join(", "),
      description: it.description || "",
      input_micro_per_1k: it.input_micro_per_1k,
      output_micro_per_1k: it.output_micro_per_1k,
      cached_input_micro_1k: it.cached_input_micro_1k,
      per_call_micro: it.per_call_micro,
    });
  };

  const openBindForModel = (model: string) => {
    const firstCh = channels[0];
    setBindModal({
      open: true,
      model,
      channelId: firstCh ? firstCh.id : 0,
      upstreamModel: firstCh?.model_mapping?.[model] || "",
    });
  };

  const handleSelectBindChannel = (channelId: number) => {
    const ch = channels.find((c) => c.id === channelId);
    setBindModal((prev) => ({
      ...prev,
      channelId,
      upstreamModel: ch?.model_mapping?.[prev.model] || "",
    }));
  };

  const toggleCapTag = (tag: string) => {
    const current = editor.capabilitiesText
      .split(",")
      .map((s) => s.trim().toLowerCase())
      .filter(Boolean);
    const next = current.includes(tag) ? current.filter((c) => c !== tag) : [...current, tag];
    setEditor({ ...editor, capabilitiesText: next.join(", ") });
  };

  const handleSaveModel = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    setError("");
    try {
      const capabilities = editor.capabilitiesText
        .split(",")
        .map((s) => s.trim().toLowerCase())
        .filter(Boolean);
      await upsertModelPricing({
        model: editor.model.trim(),
        model_type: editor.model_type,
        display_name: editor.display_name.trim(),
        provider_owner: editor.provider_owner.trim(),
        context_window: Number(editor.context_window) || 0,
        capabilities,
        description: editor.description.trim(),
        input_micro_per_1k: Number(editor.input_micro_per_1k) || 0,
        output_micro_per_1k: Number(editor.output_micro_per_1k) || 0,
        cached_input_micro_1k: Number(editor.cached_input_micro_1k) || 0,
        per_call_micro: Number(editor.per_call_micro) || 0,
        status: 1,
      });
      setEditor(EMPTY_EDITOR);
      setNotice(`已保存模型「${editor.model.trim()}」目录与计费配置，全局路由缓存已热更新`);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "保存模型失败");
    } finally {
      setSaving(false);
    }
  };

  const handleBindSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const targetCh = channels.find((c) => c.id === bindModal.channelId);
    if (!targetCh) {
      setError("请先在「上游渠道与熔断」页面创建至少一个可用云渠道");
      return;
    }
    setSaving(true);
    setError("");
    try {
      const models = targetCh.models.includes(bindModal.model)
        ? [...targetCh.models]
        : [...targetCh.models, bindModal.model];
      const nextMapping = { ...(targetCh.model_mapping || {}) };
      const mappedVal = bindModal.upstreamModel.trim();
      if (mappedVal && mappedVal !== bindModal.model) {
        nextMapping[bindModal.model] = mappedVal;
      } else {
        delete nextMapping[bindModal.model];
      }
      await updateChannel(targetCh.id, {
        models,
        model_mapping: nextMapping,
      });
      setBindModal(EMPTY_BIND);
      setNotice(
        `已将模型「${bindModal.model}」绑定至渠道「#${targetCh.id} ${targetCh.name}」${
          mappedVal && mappedVal !== bindModal.model ? `（映射 → ${mappedVal}）` : ""
        }`,
      );
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "绑定渠道失败");
    } finally {
      setSaving(false);
    }
  };

  const handleDeleteModel = async (it: ModelCatalogItem) => {
    if (it.id <= 0) return;
    try {
      await deleteModelPricing(it.id);
      setNotice(`已从目录删除模型计费条目「${it.model}」`);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "删除模型失败");
    }
  };

  return (
    <AppShell>
      <div className="space-y-6">
        {/* Header */}
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div>
            <div className="flex items-center gap-2.5">
              <Layers className="h-6 w-6 text-indigo-600 dark:text-indigo-400" />
              <h1 className="text-2xl font-semibold tracking-tight text-slate-900 dark:text-white">
                模型管理与多云映射中心
              </h1>
            </div>
            <p className="mt-1 text-sm text-slate-500 dark:text-slate-400">
              统一治理企业内部标准模型名称、能力标签、微配额单价及跨微软云 Azure / 移动云 / 私有云渠道绑定关系
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Link
              href="/channels"
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 py-2 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-800 dark:bg-[#0f1624] dark:text-slate-300 dark:hover:bg-slate-800"
            >
              <ExternalLink className="h-3.5 w-3.5" />
              上游云渠道池
            </Link>
            <button
              type="button"
              onClick={() => void loadAll()}
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 py-2 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-800 dark:bg-[#0f1624] dark:text-slate-300 dark:hover:bg-slate-800"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} />
              刷新目录
            </button>
            <button
              type="button"
              onClick={() => setEditor({ ...EMPTY_EDITOR, open: true })}
              className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 py-2 text-xs font-semibold text-white shadow-sm hover:bg-indigo-500"
            >
              <Plus className="h-4 w-4" />
              新增 / 注册模型
            </button>
          </div>
        </div>

        {/* Summary KPI Cards */}
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
          <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
            <div className="text-xs text-slate-500 dark:text-slate-400">目录纳管模型总数</div>
            <div className="mt-1 text-2xl font-semibold text-slate-900 tabular-nums dark:text-white">
              {summary.total_models}
            </div>
          </div>
          <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
            <div className="text-xs text-slate-500 dark:text-slate-400">已绑定可用模型</div>
            <div className="mt-1 text-2xl font-semibold text-emerald-600 tabular-nums dark:text-emerald-300">
              {summary.bound_models}
              <span className="ml-1.5 text-xs font-normal text-slate-500 dark:text-slate-400">
                ({summary.healthy_models} 健康)
              </span>
            </div>
          </div>
          <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
            <div className="text-xs text-slate-500 dark:text-slate-400">待配置上游渠道</div>
            <div className="mt-1 text-2xl font-semibold text-amber-600 tabular-nums dark:text-amber-300">
              {summary.unbound_models}
            </div>
          </div>
          <div className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
            <div className="text-xs text-slate-500 dark:text-slate-400">已接入上游云渠道</div>
            <div className="mt-1 text-2xl font-semibold text-indigo-600 tabular-nums dark:text-indigo-300">
              {summary.total_channels}
            </div>
          </div>
        </div>

        {/* Filters */}
        <div className="flex flex-col gap-3 rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
          <div className="flex flex-wrap items-center gap-3">
            <div className="relative min-w-[240px] flex-1">
              <Search className="pointer-events-none absolute left-3 top-2.5 h-4 w-4 text-slate-400" />
              <input
                value={searchQ}
                onChange={(e) => setSearchQ(e.target.value)}
                placeholder="搜索模型名 / 中文名 / 归属方 / 渠道 / 区域 / Azure Deployment..."
                className="w-full rounded-lg border border-slate-200 bg-slate-50 py-2 pl-9 pr-3 text-xs text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
              />
            </div>

            <select
              value={vendor}
              onChange={(e) => setVendor(e.target.value)}
              className="rounded-lg border border-slate-200 bg-slate-50 px-3 py-2 text-xs text-slate-800 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-200"
            >
              <option value="">全部云厂商</option>
              <option value="azure">微软云 Azure</option>
              <option value="cmcc">中国移动云</option>
              <option value="private">私有云 vLLM</option>
              <option value="openai">OpenAI 官方/兼容</option>
              <option value="anthropic">Anthropic</option>
            </select>

            <div className="inline-flex rounded-lg border border-slate-200 bg-slate-50 p-0.5 text-xs dark:border-slate-700 dark:bg-[#090d16]">
              {[
                { key: "", label: "全部状态" },
                { key: "bound", label: "已绑定" },
                { key: "unbound", label: "待绑定" },
              ].map((opt) => (
                <button
                  key={opt.key || "all"}
                  type="button"
                  onClick={() => setBoundFilter(opt.key)}
                  className={`rounded-md px-2.5 py-1 font-medium transition ${
                    boundFilter === opt.key
                      ? "bg-white text-indigo-600 shadow-xs dark:bg-indigo-600 dark:text-white"
                      : "text-slate-600 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-200"
                  }`}
                >
                  {opt.label}
                </button>
              ))}
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-1.5 text-xs">
            {[
              { key: "", label: "全部模态" },
              { key: "chat", label: "文本/推理 Chat" },
              { key: "embedding", label: "向量 Embedding" },
              { key: "rerank", label: "精排 Rerank" },
              { key: "image", label: "文生图 Image" },
              { key: "audio_tts", label: "语音合成 TTS" },
              { key: "audio_stt", label: "语音识别 STT" },
            ].map((t) => (
              <button
                key={t.key || "all-types"}
                type="button"
                onClick={() => setModelType(t.key)}
                className={`rounded-full border px-3 py-1 transition ${
                  modelType === t.key
                    ? "border-indigo-500 bg-indigo-50 font-medium text-indigo-700 dark:border-indigo-400 dark:bg-indigo-500/20 dark:text-indigo-200"
                    : "border-slate-200 bg-slate-50 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-400 dark:hover:text-slate-200"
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
        {notice && (
          <div className="flex items-center justify-between rounded-xl border border-emerald-200 bg-emerald-50 px-4 py-2.5 text-xs text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-300">
            <span>{notice}</span>
            <button type="button" onClick={() => setNotice("")} className="text-emerald-600 hover:underline dark:text-emerald-200">
              关闭
            </button>
          </div>
        )}

        {/* Model Catalog Cards */}
        <div className="space-y-3">
          {items.length === 0 ? (
            <div className="rounded-xl border border-slate-200 bg-white px-6 py-12 text-center text-sm text-slate-500 shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:text-slate-400">
              {loading ? "正在聚合多云模型目录..." : "当前筛选条件下暂无模型，请调整筛选或点击右上角新增模型。"}
            </div>
          ) : (
            items.map((it) => (
              <div
                key={it.model}
                className="rounded-xl border border-slate-200 bg-white p-4 shadow-sm transition hover:border-indigo-300/80 dark:border-slate-800/90 dark:bg-[#0f1624] dark:shadow-none dark:hover:border-indigo-500/40"
              >
                <div className="flex flex-wrap items-start justify-between gap-4">
                  <div className="min-w-0 flex-1 space-y-2">
                    {/* Title & Metadata Badges */}
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-base font-semibold text-slate-900 dark:text-white">
                        {it.display_name || it.model}
                      </span>
                      <code className="rounded bg-slate-100 px-2 py-0.5 font-mono text-xs text-slate-800 ring-1 ring-slate-200 dark:bg-slate-800 dark:text-slate-200 dark:ring-slate-700">
                        {it.model}
                      </code>
                      {it.provider_owner && (
                        <span className="rounded bg-indigo-50 px-2 py-0.5 text-[11px] font-medium text-indigo-700 dark:bg-indigo-500/15 dark:text-indigo-300">
                          {it.provider_owner}
                        </span>
                      )}
                      <span className="rounded bg-slate-100 px-2 py-0.5 text-[11px] font-medium text-slate-700 dark:bg-slate-800 dark:text-slate-300">
                        {MODEL_TYPE_LABELS[it.model_type] || it.model_type}
                      </span>
                      {it.context_window && it.context_window > 0 ? (
                        <span className="inline-flex items-center gap-1 rounded bg-slate-100 px-2 py-0.5 text-[11px] text-slate-600 dark:bg-slate-800 dark:text-slate-300">
                          <Cpu className="h-3 w-3" />
                          {formatContextWindow(it.context_window)} 上下文
                        </span>
                      ) : null}
                      {it.channel_count > 0 ? (
                        <span
                          className={`rounded-full px-2.5 py-0.5 text-[11px] font-medium ${
                            it.healthy_count > 0
                              ? "border border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-500/15 dark:text-emerald-300"
                              : "border border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/15 dark:text-rose-300"
                          }`}
                        >
                          {it.channel_count} 个渠道 · {it.healthy_count} 健康
                        </span>
                      ) : (
                        <span className="rounded-full border border-amber-200 bg-amber-50 px-2.5 py-0.5 text-[11px] font-medium text-amber-700 dark:border-amber-500/30 dark:bg-amber-500/15 dark:text-amber-300">
                          待绑定上游渠道
                        </span>
                      )}
                    </div>

                    {it.description && (
                      <p className="text-xs leading-relaxed text-slate-600 dark:text-slate-400">{it.description}</p>
                    )}

                    {/* Capabilities + Pricing */}
                    <div className="flex flex-wrap items-center gap-x-5 gap-y-1.5 text-[11px]">
                      {it.capabilities && it.capabilities.length > 0 && (
                        <div className="flex flex-wrap items-center gap-1">
                          {it.capabilities.map((cap) => (
                            <span
                              key={cap}
                              className="rounded border border-slate-200 bg-slate-50 px-1.5 py-0.5 font-mono text-[10px] text-slate-600 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-300"
                            >
                              {cap}
                            </span>
                          ))}
                        </div>
                      )}
                      <div className="flex flex-wrap items-center gap-3 text-slate-500 tabular-nums dark:text-slate-400">
                        <span>
                          输入 <strong className="text-slate-800 dark:text-slate-200">{formatMicroQuota(it.input_micro_per_1k)}</strong>/1K
                        </span>
                        <span>
                          输出 <strong className="text-slate-800 dark:text-slate-200">{formatMicroQuota(it.output_micro_per_1k)}</strong>/1K
                        </span>
                        <span>
                          缓存 <strong className="text-emerald-600 dark:text-emerald-300">{formatMicroQuota(it.cached_input_micro_1k)}</strong>/1K
                        </span>
                        {it.per_call_micro > 0 && (
                          <span>
                            按次 <strong className="text-indigo-600 dark:text-indigo-300">{formatMicroQuota(it.per_call_micro)}</strong>
                          </span>
                        )}
                      </div>
                    </div>

                    {/* Multi-Cloud Bindings */}
                    <div className="pt-1">
                      {it.bindings.length === 0 ? (
                        <div className="inline-flex items-center gap-2 rounded-lg border border-dashed border-slate-300 bg-slate-50/70 px-3 py-1.5 text-[11px] text-slate-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-400">
                          <span>尚未绑定云厂商渠道，业务无法路由此模型。</span>
                          <button
                            type="button"
                            onClick={() => openBindForModel(it.model)}
                            className="font-semibold text-indigo-600 hover:underline dark:text-indigo-400"
                          >
                            立即绑定渠道 →
                          </button>
                        </div>
                      ) : (
                        <div className="flex flex-wrap gap-2">
                          {it.bindings.map((b) => {
                            const vMeta = getVendorMeta(b.vendor, b.provider_type);
                            return (
                              <div
                                key={`${it.model}-${b.channel_id}`}
                                className="inline-flex flex-wrap items-center gap-1.5 rounded-lg border border-slate-200 bg-slate-50 px-2.5 py-1.5 text-[11px] dark:border-slate-700/80 dark:bg-[#090d16]"
                              >
                                <span className={`h-2 w-2 rounded-full ${breakerDotClass(b.channel_status, b.breaker_state)}`} />
                                <span className={`rounded border px-1.5 py-0.5 text-[10px] font-medium ${vMeta.badgeClass}`}>
                                  {vMeta.label}
                                </span>
                                <span className="font-medium text-slate-800 dark:text-slate-200">
                                  #{b.channel_id} {b.channel_name}
                                </span>
                                {b.region && (
                                  <span className="rounded bg-slate-200/70 px-1.5 py-0.5 text-[10px] text-slate-600 dark:bg-slate-800 dark:text-slate-400">
                                    {b.region}
                                  </span>
                                )}
                                <span className="text-[10px] text-slate-500 tabular-nums">
                                  P{b.priority} · {b.ewma_ttft_ms > 0 ? `${b.ewma_ttft_ms.toFixed(0)}ms` : "空闲"}
                                </span>
                                {b.mapped && (
                                  <span className="inline-flex items-center gap-1 rounded bg-amber-50 px-1.5 py-0.5 font-mono text-[10px] text-amber-700 ring-1 ring-amber-200 dark:bg-amber-500/15 dark:text-amber-300 dark:ring-amber-500/30">
                                    <span>{it.model}</span>
                                    <ArrowRight className="h-2.5 w-2.5" />
                                    <span className="font-semibold">{b.upstream_model}</span>
                                  </span>
                                )}
                              </div>
                            );
                          })}
                        </div>
                      )}
                    </div>
                  </div>

                  {/* Card Actions */}
                  <div className="flex shrink-0 items-center gap-1.5">
                    <button
                      type="button"
                      onClick={() => openBindForModel(it.model)}
                      className="inline-flex items-center gap-1 rounded-lg border border-indigo-200 bg-indigo-50 px-2.5 py-1.5 text-xs font-medium text-indigo-700 hover:bg-indigo-100 dark:border-indigo-500/30 dark:bg-indigo-500/15 dark:text-indigo-300 dark:hover:bg-indigo-500/25"
                    >
                      <Link2 className="h-3.5 w-3.5" />
                      绑定到渠道
                    </button>
                    <button
                      type="button"
                      onClick={() => openEditorForItem(it)}
                      className="inline-flex items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-800/80 dark:text-slate-200 dark:hover:bg-slate-700"
                    >
                      <Pencil className="h-3.5 w-3.5" />
                      编辑
                    </button>
                    {it.id > 0 && (
                      <button
                        type="button"
                        onClick={() => void handleDeleteModel(it)}
                        title="删除定价条目"
                        className="rounded-lg border border-rose-200 p-1.5 text-rose-600 hover:bg-rose-50 dark:border-rose-500/30 dark:text-rose-300 dark:hover:bg-rose-500/15"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    )}
                  </div>
                </div>
              </div>
            ))
          )}
        </div>
      </div>

      {/* Add / Edit Model Metadata & Pricing Modal */}
      {editor.open && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 px-4 backdrop-blur-xs dark:bg-black/70">
          <div className="max-h-[90vh] w-full max-w-xl overflow-y-auto rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-700 dark:bg-[#0f1624]">
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-lg font-semibold text-slate-900 dark:text-white">注册 / 编辑模型目录与计费</h2>
              <button
                type="button"
                onClick={() => setEditor(EMPTY_EDITOR)}
                className="text-slate-400 hover:text-slate-700 dark:hover:text-white"
              >
                <X className="h-5 w-5" />
              </button>
            </div>
            <form onSubmit={handleSaveModel} className="space-y-3.5 text-xs">
              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">标准逻辑模型标识</label>
                  <input
                    required
                    value={editor.model}
                    onChange={(e) => setEditor({ ...editor, model: e.target.value })}
                    placeholder="如 deepseek-r1 / gpt-4o"
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 font-mono text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">模型展示名称</label>
                  <input
                    value={editor.display_name}
                    onChange={(e) => setEditor({ ...editor, display_name: e.target.value })}
                    placeholder="如 DeepSeek Reasoner (R1)"
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
              </div>

              <div className="grid grid-cols-3 gap-3">
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">模态类型</label>
                  <select
                    value={editor.model_type}
                    onChange={(e) => setEditor({ ...editor, model_type: e.target.value })}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  >
                    <option value="chat">chat (文本/推理)</option>
                    <option value="embedding">embedding (向量)</option>
                    <option value="rerank">rerank (精排)</option>
                    <option value="image">image (文生图)</option>
                    <option value="audio_tts">audio_tts (语音合成)</option>
                    <option value="audio_stt">audio_stt (语音识别)</option>
                  </select>
                </div>
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">模型归属方</label>
                  <input
                    value={editor.provider_owner}
                    onChange={(e) => setEditor({ ...editor, provider_owner: e.target.value })}
                    placeholder="OpenAI / DeepSeek / Qwen"
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">上下文窗口 (Tokens)</label>
                  <input
                    type="number"
                    value={editor.context_window}
                    onChange={(e) => setEditor({ ...editor, context_window: Number(e.target.value) })}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
              </div>

              <div>
                <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">能力标签（英文逗号分隔或点击快选）</label>
                <input
                  value={editor.capabilitiesText}
                  onChange={(e) => setEditor({ ...editor, capabilitiesText: e.target.value })}
                  className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 font-mono text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                />
                <div className="mt-1.5 flex flex-wrap gap-1">
                  {QUICK_CAP_TAGS.map((tag) => {
                    const active = editor.capabilitiesText
                      .split(",")
                      .map((s) => s.trim().toLowerCase())
                      .includes(tag);
                    return (
                      <button
                        key={tag}
                        type="button"
                        onClick={() => toggleCapTag(tag)}
                        className={`rounded border px-2 py-0.5 font-mono text-[10px] transition ${
                          active
                            ? "border-indigo-500 bg-indigo-50 text-indigo-700 dark:border-indigo-400 dark:bg-indigo-500/20 dark:text-indigo-200"
                            : "border-slate-200 bg-slate-50 text-slate-500 hover:text-slate-800 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-400"
                        }`}
                      >
                        {tag}
                      </button>
                    );
                  })}
                </div>
              </div>

              <div>
                <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">适用场景说明</label>
                <input
                  value={editor.description}
                  onChange={(e) => setEditor({ ...editor, description: e.target.value })}
                  placeholder="说明该模型推荐承接的业务场景与云厂商映射建议..."
                  className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                />
              </div>

              <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">输入单价 (mq/1K)</label>
                  <input
                    type="number"
                    value={editor.input_micro_per_1k}
                    onChange={(e) => setEditor({ ...editor, input_micro_per_1k: Number(e.target.value) })}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">输出单价 (mq/1K)</label>
                  <input
                    type="number"
                    value={editor.output_micro_per_1k}
                    onChange={(e) => setEditor({ ...editor, output_micro_per_1k: Number(e.target.value) })}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">缓存命中 (mq/1K)</label>
                  <input
                    type="number"
                    value={editor.cached_input_micro_1k}
                    onChange={(e) => setEditor({ ...editor, cached_input_micro_1k: Number(e.target.value) })}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-slate-700 dark:text-slate-300">按次附加费 (mq)</label>
                  <input
                    type="number"
                    value={editor.per_call_micro}
                    onChange={(e) => setEditor({ ...editor, per_call_micro: Number(e.target.value) })}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
              </div>

              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setEditor(EMPTY_EDITOR)}
                  className="rounded-lg border border-slate-200 px-4 py-2 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                >
                  取消
                </button>
                <button
                  type="submit"
                  disabled={saving}
                  className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
                >
                  {saving ? "保存中..." : "保存模型并热更新"}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Quick Bind Model -> Cloud Channel Modal */}
      {bindModal.open && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 px-4 backdrop-blur-xs dark:bg-black/70">
          <div className="w-full max-w-md rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-700 dark:bg-[#0f1624]">
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-lg font-semibold text-slate-900 dark:text-white">
                将模型 <code className="font-mono text-indigo-600 dark:text-indigo-300">{bindModal.model}</code> 绑定至云渠道
              </h2>
              <button
                type="button"
                onClick={() => setBindModal(EMPTY_BIND)}
                className="text-slate-400 hover:text-slate-700 dark:hover:text-white"
              >
                <X className="h-5 w-5" />
              </button>
            </div>
            <form onSubmit={handleBindSubmit} className="space-y-4 text-xs">
              <div>
                <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">选择目标上游渠道</label>
                <select
                  value={bindModal.channelId}
                  onChange={(e) => handleSelectBindChannel(Number(e.target.value))}
                  className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                >
                  {channels.map((ch) => {
                    const vm = getVendorMeta(ch.vendor, ch.provider_type);
                    return (
                      <option key={ch.id} value={ch.id}>
                        #{ch.id} {ch.name} [{vm.label} · {ch.region || ch.provider_type}]
                      </option>
                    );
                  })}
                </select>
              </div>

              <div>
                <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">
                  上游真实模型名 / Azure Deployment 映射（可选）
                </label>
                <input
                  value={bindModal.upstreamModel}
                  onChange={(e) => setBindModal({ ...bindModal, upstreamModel: e.target.value })}
                  placeholder={`留空表示直传 ${bindModal.model}；如填写 gpt-4o-eastasia-deploy 将自动重写`}
                  className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 font-mono text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                />
                <p className="mt-1 text-[11px] text-slate-500 dark:text-slate-400">
                  保存后将自动写入渠道 <code className="font-mono">models</code> 与{" "}
                  <code className="font-mono">model_mapping</code> 并立即同步全集群路由快照。
                </p>
              </div>

              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setBindModal(EMPTY_BIND)}
                  className="rounded-lg border border-slate-200 px-4 py-2 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                >
                  取消
                </button>
                <button
                  type="submit"
                  disabled={saving || bindModal.channelId === 0}
                  className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
                >
                  {saving ? "绑定中..." : "确认绑定并热更新"}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </AppShell>
  );
}
