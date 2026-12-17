"use client";

import { useCallback, useEffect, useMemo, useState } from "react";
import Link from "next/link";
import {
  ArrowRight,
  Check,
  ChevronRight,
  Coins,
  Copy,
  Cpu,
  ExternalLink,
  Eye,
  EyeOff,
  KeySquare,
  Layers,
  Link2,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Sparkles,
  Trash2,
  Unlink,
  X,
} from "lucide-react";

import { AppShell } from "@/components/AppShell";
import {
  MODEL_BRAND_META,
  ModelBrandIcon,
  resolveModelBrandKey,
  type ModelBrandKey,
} from "@/components/ModelBrandIcon";
import {
  deleteModelPricing,
  ensureDefaultPricings,
  listChannels,
  listCredentials,
  listModelsCatalog,
  registerModel,
  updateChannel,
} from "@/lib/api";
import { copyToClipboard } from "@/lib/clipboard";
import { formatMicroQuota } from "@/lib/format";
import type { Channel, ModelCatalogItem, ProviderCredential } from "@/lib/types";
import { getVendorMeta, LOCAL_MOCK_URL, MODEL_TYPE_LABELS, VENDOR_META, VENDOR_PRESETS, type VendorKey } from "@/lib/vendors";

type RegisterBindingMode = "credential" | "new_credential" | "existing_channel" | "none";

interface ModelEditorState {
  open: boolean;
  isEdit: boolean;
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
  binding_mode: RegisterBindingMode;
  credential_id: number;
  channel_id: number;
  channel_name: string;
  upstream_model: string;
  tier_groups_text: string;
  priority: number;
  weight: number;
  credential_name: string;
  vendor: string;
  provider_type: string;
  region: string;
  api_version: string;
  base_url: string;
  api_key: string;
}

const EMPTY_EDITOR: ModelEditorState = {
  open: false,
  isEdit: false,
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
  binding_mode: "credential",
  credential_id: 0,
  channel_id: 0,
  channel_name: "",
  upstream_model: "",
  tier_groups_text: "default, vip, enterprise",
  priority: 20,
  weight: 100,
  credential_name: "",
  vendor: "azure",
  provider_type: "azure_openai",
  region: "eastasia",
  api_version: "2024-10-21",
  base_url: LOCAL_MOCK_URL,
  api_key: "",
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

function isModelUnpriced(it: ModelCatalogItem): boolean {
  return (
    it.id <= 0 ||
    (it.input_micro_per_1k <= 0 &&
      it.output_micro_per_1k <= 0 &&
      it.cached_input_micro_1k <= 0 &&
      it.per_call_micro <= 0)
  );
}

function formatShortNumber(n: number): string {
  if (n >= 1_000_000) return `${Number((n / 1_000_000).toFixed(2))}M`;
  if (n >= 1_000) return `${Number((n / 1_000).toFixed(2))}K`;
  return String(Math.round(n));
}

function formatCompactPriceLabel(it: ModelCatalogItem): string {
  if (isModelUnpriced(it)) return "未定价";
  if (it.per_call_micro > 0 && it.input_micro_per_1k === 0 && it.output_micro_per_1k === 0) {
    return `${formatShortNumber(it.per_call_micro)}/次`;
  }
  if (it.output_micro_per_1k > 0) {
    return `${formatShortNumber(it.input_micro_per_1k)}/${formatShortNumber(it.output_micro_per_1k)} mq`;
  }
  return `${formatShortNumber(it.input_micro_per_1k)} mq/1K`;
}

const SHORT_TYPE_LABELS: Record<string, string> = {
  chat: "对话",
  embedding: "向量",
  rerank: "精排",
  image: "生图",
  audio_tts: "语音合成",
  audio_stt: "语音识别",
};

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
  const [credentials, setCredentials] = useState<ProviderCredential[]>([]);
  const [showNewCredKey, setShowNewCredKey] = useState(false);
  const [searchQ, setSearchQ] = useState("");
  const [modelType, setModelType] = useState("");
  const [vendor, setVendor] = useState("");
  const [boundFilter, setBoundFilter] = useState("");
  const [brandFilter, setBrandFilter] = useState<ModelBrandKey | "all">("all");
  const [selectedModelId, setSelectedModelId] = useState<string | null>(null);
  const [copiedModelId, setCopiedModelId] = useState<string | null>(null);
  const [creatingPricing, setCreatingPricing] = useState(false);
  const [unbindingChannelId, setUnbindingChannelId] = useState<number | null>(null);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const [editor, setEditor] = useState<ModelEditorState>(EMPTY_EDITOR);
  const [bindModal, setBindModal] = useState<BindModalState>(EMPTY_BIND);

  const selectedItem = useMemo(
    () => (selectedModelId ? items.find((i) => i.model === selectedModelId) || null : null),
    [items, selectedModelId],
  );

  const brandGroups = useMemo(() => {
    const map = new Map<ModelBrandKey, ModelCatalogItem[]>();
    for (const it of items) {
      const bk = resolveModelBrandKey(it);
      const list = map.get(bk) || [];
      list.push(it);
      map.set(bk, list);
    }
    return Array.from(map.entries())
      .map(([key, groupItems]) => ({
        meta: MODEL_BRAND_META[key],
        items: [...groupItems].sort((a, b) => a.model.localeCompare(b.model)),
      }))
      .sort((a, b) => a.meta.order - b.meta.order);
  }, [items]);

  const visibleGroups = useMemo(
    () => (brandFilter === "all" ? brandGroups : brandGroups.filter((g) => g.meta.key === brandFilter)),
    [brandGroups, brandFilter],
  );

  const loadAll = useCallback(async () => {
    setLoading(true);
    try {
      const [cat, chs, creds] = await Promise.all([
        listModelsCatalog({
          q: searchQ,
          model_type: modelType,
          vendor,
          bound: boundFilter,
        }),
        listChannels(),
        listCredentials(),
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
      setCredentials(creds);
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

  const openNewModelModal = () => {
    setShowNewCredKey(false);
    setEditor({
      ...EMPTY_EDITOR,
      open: true,
      isEdit: false,
      binding_mode: credentials.length > 0 ? "credential" : "new_credential",
      credential_id: credentials[0]?.id || 0,
      channel_id: channels[0]?.id || 0,
    });
  };

  const openEditorForItem = (it: ModelCatalogItem) => {
    setShowNewCredKey(false);
    setEditor({
      ...EMPTY_EDITOR,
      open: true,
      isEdit: true,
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
      binding_mode: "none",
      credential_id: credentials[0]?.id || 0,
      channel_id: channels[0]?.id || 0,
    });
  };

  const openBindForModel = (model: string, presetChannelId?: number) => {
    const targetCh = presetChannelId ? channels.find((c) => c.id === presetChannelId) : channels[0];
    setBindModal({
      open: true,
      model,
      channelId: targetCh ? targetCh.id : 0,
      upstreamModel: targetCh?.model_mapping?.[model] || "",
    });
  };

  const handleCopyModelId = async (model: string) => {
    const ok = await copyToClipboard(model);
    if (ok) {
      setCopiedModelId(model);
      setTimeout(() => setCopiedModelId((curr) => (curr === model ? null : curr)), 1500);
    }
  };

  const handleEnsureSinglePricing = async (model: string) => {
    setCreatingPricing(true);
    setError("");
    try {
      const res = await ensureDefaultPricings([model]);
      setNotice(res.message || `已为模型「${model}」补录默认计费单价`);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "补录默认计费失败");
    } finally {
      setCreatingPricing(false);
    }
  };

  const handleUnbindFromChannel = async (model: string, channelId: number) => {
    const targetCh = channels.find((c) => c.id === channelId);
    if (!targetCh) return;
    const nextModels = (targetCh.models || []).filter((m) => m.toLowerCase() !== model.toLowerCase());
    if (targetCh.status === 1 && nextModels.length === 0) {
      setError(`渠道「#${targetCh.id} ${targetCh.name}」当前仅承载此一个启用模型，无法清空；请先在渠道页停用或添加其他模型`);
      return;
    }
    setUnbindingChannelId(channelId);
    setError("");
    try {
      const nextMapping = { ...(targetCh.model_mapping || {}) };
      for (const k of Object.keys(nextMapping)) {
        if (k.toLowerCase() === model.toLowerCase()) {
          delete nextMapping[k];
        }
      }
      await updateChannel(targetCh.id, {
        models: nextModels,
        model_mapping: nextMapping,
      });
      setNotice(`已将模型「${model}」从渠道「#${targetCh.id} ${targetCh.name}」解绑并热更新路由`);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "解绑渠道失败");
    } finally {
      setUnbindingChannelId(null);
    }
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

  const applyNewCredPreset = (presetKey: VendorKey) => {
    const preset = VENDOR_PRESETS.find((p) => p.id === presetKey);
    if (!preset) return;
    setEditor((prev) => ({
      ...prev,
      credential_name: prev.credential_name || `${preset.nameTemplate}凭证`,
      vendor: preset.vendor,
      provider_type: preset.provider_type,
      region: preset.region,
      api_version: preset.api_version,
      base_url: preset.base_url,
      priority: preset.priority,
    }));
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
      const tierGroups = editor.tier_groups_text
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);

      const res = await registerModel({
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
        binding_mode: editor.binding_mode,
        credential_id: editor.binding_mode === "credential" ? Number(editor.credential_id) : undefined,
        channel_id: editor.binding_mode === "existing_channel" ? Number(editor.channel_id) : undefined,
        channel_name: editor.channel_name.trim() || undefined,
        upstream_model: editor.upstream_model.trim() || undefined,
        tier_groups: tierGroups.length > 0 ? tierGroups : ["default", "vip", "enterprise"],
        priority: Number(editor.priority) || 20,
        weight: Number(editor.weight) || 100,
        ...(editor.binding_mode === "new_credential"
          ? {
              credential_name: editor.credential_name.trim() || `${editor.model.trim()}-外部凭证`,
              vendor: editor.vendor.trim(),
              provider_type: editor.provider_type.trim(),
              region: editor.region.trim(),
              api_version: editor.api_version.trim(),
              base_url: editor.base_url.trim(),
              api_key: editor.api_key.trim(),
            }
          : {}),
      });
      setEditor(EMPTY_EDITOR);
      setNotice(res.message || `已保存模型「${editor.model.trim()}」目录与绑定配置，全局路由缓存已热更新`);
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
      <div className="space-y-5">
        {/* Header */}
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div>
            <div className="flex items-center gap-2.5">
              <Layers className="h-6 w-6 text-indigo-600 dark:text-indigo-400" />
              <h1 className="text-2xl font-semibold tracking-tight text-slate-900 dark:text-white">
                模型广场与多云映射中心
              </h1>
            </div>
            <p className="mt-1 text-xs text-slate-500 dark:text-slate-400">
              共 <strong className="text-slate-800 dark:text-slate-200">{summary.total_models}</strong> 个模型 · 来自{" "}
              <strong className="text-slate-800 dark:text-slate-200">{brandGroups.length}</strong> 个厂商 · 已绑定{" "}
              <strong className="text-emerald-600 dark:text-emerald-400">{summary.bound_models}</strong>（{summary.healthy_models}{" "}
              健康） · 待绑定{" "}
              <strong className="text-amber-600 dark:text-amber-400">{summary.unbound_models}</strong> · 接入{" "}
              <strong className="text-indigo-600 dark:text-indigo-400">{summary.total_channels}</strong> 条渠道
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Link
              href="/credentials"
              className="inline-flex items-center gap-1.5 rounded-lg border border-indigo-200 bg-indigo-50 px-3 py-1.5 text-xs font-medium text-indigo-700 hover:bg-indigo-100 dark:border-indigo-500/30 dark:bg-indigo-500/15 dark:text-indigo-300 dark:hover:bg-indigo-500/25"
            >
              <KeySquare className="h-3.5 w-3.5" />
              外部凭证库
            </Link>
            <Link
              href="/channels"
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-800 dark:bg-[#0f1624] dark:text-slate-300 dark:hover:bg-slate-800"
            >
              <ExternalLink className="h-3.5 w-3.5" />
              上游云渠道池
            </Link>
            <button
              type="button"
              onClick={() => void loadAll()}
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-800 dark:bg-[#0f1624] dark:text-slate-300 dark:hover:bg-slate-800"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} />
              刷新目录
            </button>
            <button
              type="button"
              onClick={openNewModelModal}
              className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 py-1.5 text-xs font-semibold text-white shadow-sm hover:bg-indigo-500"
            >
              <Plus className="h-4 w-4" />
              新增 / 注册模型
            </button>
          </div>
        </div>

        {/* Search, Secondary Filters & Brand Pills (Plaza Style) */}
        <div className="space-y-3 rounded-xl border border-slate-200/90 bg-white p-3.5 shadow-xs dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
          <div className="flex flex-wrap items-center gap-2.5">
            <div className="relative min-w-[220px] flex-1">
              <Search className="pointer-events-none absolute left-3 top-2 h-3.5 w-3.5 text-slate-400" />
              <input
                value={searchQ}
                onChange={(e) => setSearchQ(e.target.value)}
                placeholder="搜索模型名或厂商 / 渠道 / Deployment..."
                className="w-full rounded-lg border border-slate-200 bg-slate-50 py-1.5 pl-8 pr-3 text-xs text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
              />
            </div>

            <select
              value={modelType}
              onChange={(e) => setModelType(e.target.value)}
              className="rounded-lg border border-slate-200 bg-slate-50 px-2.5 py-1.5 text-xs text-slate-700 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-200"
            >
              <option value="">全部模态</option>
              <option value="chat">文本 / 推理 Chat</option>
              <option value="embedding">向量 Embedding</option>
              <option value="rerank">精排 Rerank</option>
              <option value="image">文生图 Image</option>
              <option value="audio_tts">语音合成 TTS</option>
              <option value="audio_stt">语音识别 STT</option>
            </select>

            <select
              value={vendor}
              onChange={(e) => setVendor(e.target.value)}
              className="rounded-lg border border-slate-200 bg-slate-50 px-2.5 py-1.5 text-xs text-slate-700 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-200"
            >
              <option value="">全部云渠道</option>
              <option value="azure">微软云 Azure</option>
              <option value="cmcc">中国移动云</option>
              <option value="private">私有云 vLLM</option>
              <option value="openai">OpenAI 官方/兼容</option>
              <option value="anthropic">Anthropic</option>
            </select>

            <div className="inline-flex rounded-lg border border-slate-200 bg-slate-50 p-0.5 text-xs dark:border-slate-700 dark:bg-[#090d16]">
              {[
                { key: "", label: "全部" },
                { key: "bound", label: "已绑定" },
                { key: "unbound", label: "待绑定" },
              ].map((opt) => (
                <button
                  key={opt.key || "all"}
                  type="button"
                  onClick={() => setBoundFilter(opt.key)}
                  className={`rounded-md px-2.5 py-1 text-[11px] font-medium transition ${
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

          {/* Model Brand Category Pills */}
          <div className="flex flex-wrap items-center gap-1.5">
            <button
              type="button"
              onClick={() => setBrandFilter("all")}
              className={`inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1 text-xs font-medium transition ${
                brandFilter === "all"
                  ? "border-slate-900 bg-slate-900 text-white dark:border-indigo-500 dark:bg-indigo-600"
                  : "border-slate-200 bg-slate-50/80 text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-300 dark:hover:bg-slate-800"
              }`}
            >
              <span>全部</span>
              <span
                className={`rounded px-1 text-[10px] tabular-nums ${
                  brandFilter === "all"
                    ? "bg-white/20 text-white"
                    : "bg-slate-200/80 text-slate-600 dark:bg-slate-800 dark:text-slate-400"
                }`}
              >
                {items.length}
              </span>
            </button>

            {brandGroups.map((group) => {
              const active = brandFilter === group.meta.key;
              return (
                <button
                  key={group.meta.key}
                  type="button"
                  onClick={() => setBrandFilter(active ? "all" : group.meta.key)}
                  className={`inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1 text-xs font-medium transition ${
                    active
                      ? "border-indigo-500 bg-indigo-50 text-indigo-700 ring-1 ring-indigo-500/20 dark:border-indigo-400 dark:bg-indigo-500/20 dark:text-indigo-200"
                      : "border-slate-200 bg-white text-slate-700 hover:border-slate-300 hover:bg-slate-50 dark:border-slate-700/90 dark:bg-[#090d16] dark:text-slate-300 dark:hover:bg-slate-800"
                  }`}
                >
                  <ModelBrandIcon brand={group.meta.key} className="h-3.5 w-3.5 shrink-0" />
                  <span>{group.meta.label}</span>
                  <span className="rounded bg-slate-100 px-1 text-[10px] text-slate-500 tabular-nums dark:bg-slate-800 dark:text-slate-400">
                    {group.items.length}
                  </span>
                </button>
              );
            })}
          </div>
        </div>

        {error && (
          <div className="rounded-xl border border-rose-200 bg-rose-50 px-4 py-2.5 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-300">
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

        {/* Brand-Grouped Compact Model Plaza Grid */}
        {visibleGroups.length === 0 ? (
          <div className="rounded-xl border border-slate-200 bg-white px-6 py-12 text-center text-sm text-slate-500 shadow-xs dark:border-slate-800 dark:bg-[#0f1624] dark:text-slate-400">
            {loading ? "正在聚合多云模型目录..." : "当前筛选条件下暂无模型，请调整筛选或点击右上角新增模型。"}
          </div>
        ) : (
          <div className="space-y-6">
            {visibleGroups.map((group) => (
              <section key={group.meta.key} className="space-y-2.5">
                <div className="flex items-center gap-2 px-0.5">
                  <ModelBrandIcon brand={group.meta.key} className="h-4 w-4 shrink-0" />
                  <h2 className="text-sm font-semibold text-slate-900 dark:text-white">{group.meta.label}</h2>
                  <span className="text-xs text-slate-400 tabular-nums dark:text-slate-500">
                    {group.items.length} 个模型
                  </span>
                </div>

                <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
                  {group.items.map((it) => {
                    const unpriced = isModelUnpriced(it);
                    const priceLabel = formatCompactPriceLabel(it);
                    const isSelected = selectedModelId === it.model;
                    const primaryBinding = it.bindings[0];
                    const hasMapping = it.bindings.some((b) => b.mapped);
                    const showSubtitle =
                      it.display_name && it.display_name.trim().toLowerCase() !== it.model.trim().toLowerCase();

                    return (
                      <div
                        key={it.model}
                        role="button"
                        tabIndex={0}
                        onClick={() => setSelectedModelId(it.model)}
                        onKeyDown={(e) => {
                          if (e.key === "Enter" || e.key === " ") {
                            e.preventDefault();
                            setSelectedModelId(it.model);
                          }
                        }}
                        className={`group flex flex-col justify-between rounded-xl border bg-white px-3.5 py-3 text-left transition hover:border-indigo-300 hover:shadow-xs dark:bg-[#0f1624] dark:hover:border-indigo-500/50 ${
                          isSelected
                            ? "border-indigo-500 ring-2 ring-indigo-500/20 dark:border-indigo-400"
                            : "border-slate-200/90 dark:border-slate-800"
                        }`}
                      >
                        {/* Top Row: Icon + Model Name + Copy + Arrow */}
                        <div className="flex items-start justify-between gap-2">
                          <div className="flex min-w-0 items-center gap-2.5">
                            <div
                              className={`flex h-8 w-8 shrink-0 items-center justify-center rounded-lg ${group.meta.tintBg}`}
                            >
                              <ModelBrandIcon brand={group.meta.key} className="h-4 w-4" />
                            </div>
                            <div className="min-w-0">
                              <div className="flex items-center gap-1">
                                <span
                                  className="truncate font-mono text-[13px] font-semibold text-slate-900 dark:text-slate-100"
                                  title={it.model}
                                >
                                  {it.model}
                                </span>
                                <button
                                  type="button"
                                  onClick={(e) => {
                                    e.stopPropagation();
                                    void handleCopyModelId(it.model);
                                  }}
                                  title="复制模型 ID"
                                  className="shrink-0 rounded p-0.5 text-slate-400 opacity-60 transition hover:bg-slate-100 hover:text-slate-700 hover:opacity-100 dark:hover:bg-slate-800 dark:hover:text-slate-200"
                                >
                                  {copiedModelId === it.model ? (
                                    <Check className="h-3 w-3 text-emerald-500" />
                                  ) : (
                                    <Copy className="h-3 w-3" />
                                  )}
                                </button>
                              </div>
                              <div className="mt-0.5 truncate text-[11px] text-slate-500 dark:text-slate-400">
                                {showSubtitle
                                  ? it.display_name
                                  : `${SHORT_TYPE_LABELS[it.model_type] || it.model_type}${
                                      it.context_window && it.context_window > 0
                                        ? ` · ${formatContextWindow(it.context_window)}`
                                        : ""
                                    }`}
                              </div>
                            </div>
                          </div>
                          <ChevronRight className="mt-1 h-4 w-4 shrink-0 text-slate-300 transition group-hover:translate-x-0.5 group-hover:text-indigo-500 dark:text-slate-600 dark:group-hover:text-indigo-400" />
                        </div>

                        {/* Bottom Micro Footer: Pricing + Channel Source */}
                        <div className="mt-3 flex items-center justify-between gap-2 border-t border-slate-100 pt-2 text-[11px] dark:border-slate-800/80">
                          <span
                            className={`inline-flex items-center gap-1.5 truncate tabular-nums ${
                              unpriced
                                ? "text-amber-600 dark:text-amber-400"
                                : "text-slate-600 dark:text-slate-400"
                            }`}
                          >
                            <span
                              className={`h-1.5 w-1.5 shrink-0 rounded-full ${
                                unpriced ? "bg-amber-500" : "bg-emerald-500"
                              }`}
                            />
                            <span className="truncate">{priceLabel}</span>
                          </span>

                          {it.channel_count === 0 ? (
                            <span className="shrink-0 rounded bg-amber-50 px-1.5 py-0.5 text-[10px] font-medium text-amber-700 dark:bg-amber-500/15 dark:text-amber-300">
                              待绑定
                            </span>
                          ) : it.channel_count === 1 && primaryBinding ? (
                            <span className="inline-flex min-w-0 items-center gap-1 text-[10px] text-slate-600 dark:text-slate-300">
                              <span
                                className={`h-1.5 w-1.5 shrink-0 rounded-full ${breakerDotClass(
                                  primaryBinding.channel_status,
                                  primaryBinding.breaker_state,
                                )}`}
                              />
                              <span className="truncate max-w-[110px]" title={primaryBinding.channel_name}>
                                {getVendorMeta(primaryBinding.vendor, primaryBinding.provider_type).shortLabel} ·{" "}
                                {primaryBinding.channel_name}
                              </span>
                            </span>
                          ) : (
                            <span className="inline-flex shrink-0 items-center gap-1 text-[10px] font-medium text-slate-600 dark:text-slate-300">
                              <span
                                className={`h-1.5 w-1.5 rounded-full ${
                                  it.healthy_count === it.channel_count
                                    ? "bg-emerald-500"
                                    : it.healthy_count > 0
                                      ? "bg-amber-500"
                                      : "bg-rose-500"
                                }`}
                              />
                              <span>{it.channel_count} 个渠道</span>
                              {hasMapping && (
                                <span className="rounded bg-amber-50 px-1 text-[9px] text-amber-700 dark:bg-amber-500/15 dark:text-amber-300">
                                  映射
                                </span>
                              )}
                            </span>
                          )}
                        </div>
                      </div>
                    );
                  })}
                </div>
              </section>
            ))}
          </div>
        )}
      </div>

      {/* Model Configuration & Multi-Cloud Routing Detail Drawer */}
      {selectedItem && (() => {
        const brandKey = resolveModelBrandKey(selectedItem);
        const brand = MODEL_BRAND_META[brandKey];
        const unpriced = isModelUnpriced(selectedItem);
        return (
          <div className="fixed inset-0 z-40 flex justify-end bg-slate-900/35 backdrop-blur-xs dark:bg-black/60">
            <div className="flex-1" onClick={() => setSelectedModelId(null)} />
            <div className="flex h-full w-full max-w-xl flex-col border-l border-slate-200 bg-white shadow-2xl dark:border-slate-800 dark:bg-[#0f1624]">
              {/* Drawer Header */}
              <div className="flex items-start justify-between gap-3 border-b border-slate-200 px-6 py-4 dark:border-slate-800">
                <div className="flex min-w-0 items-start gap-3">
                  <div className={`flex h-10 w-10 shrink-0 items-center justify-center rounded-xl ${brand.tintBg}`}>
                    <ModelBrandIcon brand={brandKey} className="h-5 w-5" />
                  </div>
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <h2 className="truncate text-base font-semibold text-slate-900 dark:text-white">
                        {selectedItem.display_name || selectedItem.model}
                      </h2>
                      <span className="rounded bg-slate-100 px-2 py-0.5 text-[11px] font-medium text-slate-700 dark:bg-slate-800 dark:text-slate-300">
                        {brand.label}
                      </span>
                    </div>
                    <div className="mt-1 flex flex-wrap items-center gap-1.5 text-xs">
                      <code className="rounded bg-slate-100 px-1.5 py-0.5 font-mono text-[11px] text-slate-800 dark:bg-slate-800 dark:text-slate-200">
                        {selectedItem.model}
                      </code>
                      <button
                        type="button"
                        onClick={() => void handleCopyModelId(selectedItem.model)}
                        className="inline-flex items-center gap-1 rounded border border-slate-200 bg-white px-1.5 py-0.5 text-[10px] text-slate-600 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300"
                      >
                        {copiedModelId === selectedItem.model ? (
                          <Check className="h-3 w-3 text-emerald-500" />
                        ) : (
                          <Copy className="h-3 w-3" />
                        )}
                        {copiedModelId === selectedItem.model ? "已复制" : "复制"}
                      </button>
                      <span className="rounded bg-indigo-50 px-1.5 py-0.5 text-[10px] font-medium text-indigo-700 dark:bg-indigo-500/15 dark:text-indigo-300">
                        {MODEL_TYPE_LABELS[selectedItem.model_type] || selectedItem.model_type}
                      </span>
                      {selectedItem.context_window && selectedItem.context_window > 0 ? (
                        <span className="inline-flex items-center gap-1 rounded bg-slate-100 px-1.5 py-0.5 text-[10px] text-slate-600 dark:bg-slate-800 dark:text-slate-300">
                          <Cpu className="h-3 w-3" />
                          {formatContextWindow(selectedItem.context_window)}
                        </span>
                      ) : null}
                    </div>
                  </div>
                </div>
                <button
                  type="button"
                  onClick={() => setSelectedModelId(null)}
                  className="rounded-lg p-1 text-slate-400 hover:bg-slate-100 hover:text-slate-700 dark:hover:bg-slate-800 dark:hover:text-white"
                >
                  <X className="h-5 w-5" />
                </button>
              </div>

              {/* Drawer Body */}
              <div className="flex-1 space-y-5 overflow-y-auto px-6 py-5 text-xs">
                {/* Description & Capabilities */}
                {(selectedItem.description || (selectedItem.capabilities && selectedItem.capabilities.length > 0)) && (
                  <div className="space-y-2">
                    {selectedItem.description && (
                      <p className="leading-relaxed text-slate-600 dark:text-slate-400">{selectedItem.description}</p>
                    )}
                    {selectedItem.capabilities && selectedItem.capabilities.length > 0 && (
                      <div className="flex flex-wrap gap-1.5">
                        {selectedItem.capabilities.map((cap) => (
                          <span
                            key={cap}
                            className="rounded-md border border-slate-200 bg-slate-50 px-2 py-0.5 font-mono text-[10px] text-slate-600 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-300"
                          >
                            {cap}
                          </span>
                        ))}
                      </div>
                    )}
                  </div>
                )}

                {/* Pricing Section */}
                <div className="rounded-xl border border-slate-200 bg-slate-50/70 p-4 dark:border-slate-800 dark:bg-[#090d16]">
                  <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-1.5 font-semibold text-slate-900 dark:text-white">
                      <Coins className="h-3.5 w-3.5 text-indigo-600 dark:text-indigo-400" />
                      <span>计费单价配置</span>
                      {unpriced && (
                        <span className="rounded bg-amber-100 px-1.5 py-0.5 text-[10px] font-medium text-amber-800 dark:bg-amber-500/20 dark:text-amber-300">
                          未定价
                        </span>
                      )}
                    </div>
                    <div className="flex items-center gap-1.5">
                      {unpriced && (
                        <button
                          type="button"
                          disabled={creatingPricing}
                          onClick={() => void handleEnsureSinglePricing(selectedItem.model)}
                          className="inline-flex items-center gap-1 rounded-lg bg-amber-600 px-2.5 py-1 text-[11px] font-semibold text-white hover:bg-amber-500 disabled:opacity-50"
                        >
                          <Sparkles className="h-3 w-3" />
                          {creatingPricing ? "补录中..." : "一键补录默认计费"}
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() => openEditorForItem(selectedItem)}
                        className="inline-flex items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 py-1 text-[11px] font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-[#0f1624] dark:text-slate-200"
                      >
                        <Pencil className="h-3 w-3" />
                        修改单价与资料
                      </button>
                    </div>
                  </div>
                  <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-4">
                    <div className="rounded-lg border border-slate-200 bg-white p-2.5 dark:border-slate-800 dark:bg-[#0f1624]">
                      <div className="text-[10px] text-slate-500 dark:text-slate-400">输入 (/1K)</div>
                      <div className="mt-1 font-semibold text-slate-900 tabular-nums dark:text-white">
                        {formatMicroQuota(selectedItem.input_micro_per_1k)}
                      </div>
                    </div>
                    <div className="rounded-lg border border-slate-200 bg-white p-2.5 dark:border-slate-800 dark:bg-[#0f1624]">
                      <div className="text-[10px] text-slate-500 dark:text-slate-400">输出 (/1K)</div>
                      <div className="mt-1 font-semibold text-slate-900 tabular-nums dark:text-white">
                        {formatMicroQuota(selectedItem.output_micro_per_1k)}
                      </div>
                    </div>
                    <div className="rounded-lg border border-slate-200 bg-white p-2.5 dark:border-slate-800 dark:bg-[#0f1624]">
                      <div className="text-[10px] text-slate-500 dark:text-slate-400">缓存命中 (/1K)</div>
                      <div className="mt-1 font-semibold text-emerald-600 tabular-nums dark:text-emerald-300">
                        {formatMicroQuota(selectedItem.cached_input_micro_1k)}
                      </div>
                    </div>
                    <div className="rounded-lg border border-slate-200 bg-white p-2.5 dark:border-slate-800 dark:bg-[#0f1624]">
                      <div className="text-[10px] text-slate-500 dark:text-slate-400">按次基础费</div>
                      <div className="mt-1 font-semibold text-indigo-600 tabular-nums dark:text-indigo-300">
                        {formatMicroQuota(selectedItem.per_call_micro)}
                      </div>
                    </div>
                  </div>
                </div>

                {/* Multi-Cloud Channel Bindings */}
                <div className="space-y-2.5">
                  <div className="flex items-center justify-between gap-2">
                    <div className="flex items-center gap-2 font-semibold text-slate-900 dark:text-white">
                      <span>多云渠道路由绑定</span>
                      <span
                        className={`rounded-full px-2 py-0.5 text-[10px] font-medium ${
                          selectedItem.healthy_count > 0
                            ? "bg-emerald-50 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300"
                            : "bg-amber-50 text-amber-700 dark:bg-amber-500/15 dark:text-amber-300"
                        }`}
                      >
                        {selectedItem.channel_count} 个渠道 · {selectedItem.healthy_count} 健康
                      </span>
                    </div>
                    <button
                      type="button"
                      onClick={() => openBindForModel(selectedItem.model)}
                      className="inline-flex items-center gap-1 rounded-lg bg-indigo-600 px-2.5 py-1 text-[11px] font-semibold text-white hover:bg-indigo-500"
                    >
                      <Link2 className="h-3 w-3" />
                      绑定到渠道
                    </button>
                  </div>

                  {selectedItem.bindings.length === 0 ? (
                    <div className="rounded-xl border border-dashed border-slate-300 bg-slate-50/70 p-5 text-center dark:border-slate-700 dark:bg-[#090d16]">
                      <p className="text-slate-500 dark:text-slate-400">尚未绑定上游云厂商渠道，当前无法路由此模型。</p>
                      <button
                        type="button"
                        onClick={() => openBindForModel(selectedItem.model)}
                        className="mt-2 inline-flex items-center gap-1 font-semibold text-indigo-600 hover:underline dark:text-indigo-400"
                      >
                        立即绑定渠道 →
                      </button>
                    </div>
                  ) : (
                    <div className="space-y-2">
                      {selectedItem.bindings.map((b) => {
                        const vMeta = getVendorMeta(b.vendor, b.provider_type);
                        const linkedCredName = channels.find((c) => c.id === b.channel_id)?.credential_name;
                        return (
                          <div
                            key={`${selectedItem.model}-${b.channel_id}`}
                            className="rounded-xl border border-slate-200 bg-slate-50/70 p-3 dark:border-slate-800 dark:bg-[#090d16]"
                          >
                            <div className="flex items-start justify-between gap-2">
                              <div className="space-y-1.5">
                                <div className="flex flex-wrap items-center gap-1.5">
                                  <span className={`h-2 w-2 rounded-full ${breakerDotClass(b.channel_status, b.breaker_state)}`} />
                                  <span className={`rounded border px-1.5 py-0.5 text-[10px] font-medium ${vMeta.badgeClass}`}>
                                    {vMeta.label}
                                  </span>
                                  <span className="font-semibold text-slate-900 dark:text-white">
                                    #{b.channel_id} {b.channel_name}
                                  </span>
                                  {b.region && (
                                    <span className="rounded bg-slate-200/70 px-1.5 py-0.5 text-[10px] text-slate-600 dark:bg-slate-800 dark:text-slate-400">
                                      {b.region}
                                    </span>
                                  )}
                                </div>

                                <div className="flex flex-wrap items-center gap-2 text-[11px] text-slate-500 tabular-nums dark:text-slate-400">
                                  <span>协议: {b.provider_type}</span>
                                  <span>·</span>
                                  <span>
                                    P{b.priority} / W{b.weight}
                                  </span>
                                  <span>·</span>
                                  <span>EWMA: {b.ewma_ttft_ms > 0 ? `${b.ewma_ttft_ms.toFixed(0)}ms` : "空闲"}</span>
                                  {linkedCredName && (
                                    <span className="inline-flex items-center gap-1 rounded bg-indigo-50 px-1.5 py-0.5 text-[10px] font-medium text-indigo-700 dark:bg-indigo-500/15 dark:text-indigo-300">
                                      <KeySquare className="h-2.5 w-2.5" />
                                      {linkedCredName}
                                    </span>
                                  )}
                                </div>

                                {b.mapped && (
                                  <div className="inline-flex items-center gap-1 rounded bg-amber-50 px-2 py-0.5 font-mono text-[10px] text-amber-700 ring-1 ring-amber-200 dark:bg-amber-500/15 dark:text-amber-300 dark:ring-amber-500/30">
                                    <span>{selectedItem.model}</span>
                                    <ArrowRight className="h-2.5 w-2.5" />
                                    <span className="font-semibold">{b.upstream_model}</span>
                                  </div>
                                )}
                              </div>

                              <div className="flex shrink-0 items-center gap-1">
                                <button
                                  type="button"
                                  onClick={() => openBindForModel(selectedItem.model, b.channel_id)}
                                  title="修改该渠道的上游模型映射名"
                                  className="rounded-lg border border-slate-200 bg-white px-2 py-1 text-[10px] font-medium text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:bg-[#0f1624] dark:text-slate-300"
                                >
                                  改映射
                                </button>
                                <button
                                  type="button"
                                  disabled={unbindingChannelId === b.channel_id}
                                  onClick={() => void handleUnbindFromChannel(selectedItem.model, b.channel_id)}
                                  title="从该渠道解除此模型的绑定"
                                  className="inline-flex items-center gap-1 rounded-lg border border-rose-200 bg-rose-50 px-2 py-1 text-[10px] font-medium text-rose-600 hover:bg-rose-100 disabled:opacity-50 dark:border-rose-500/30 dark:bg-rose-500/15 dark:text-rose-300"
                                >
                                  <Unlink className="h-2.5 w-2.5" />
                                  {unbindingChannelId === b.channel_id ? "解绑中" : "解绑"}
                                </button>
                              </div>
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  )}
                </div>
              </div>

              {/* Drawer Footer */}
              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-slate-200 px-6 py-3.5 text-xs dark:border-slate-800">
                {selectedItem.id > 0 ? (
                  <button
                    type="button"
                    onClick={async () => {
                      await handleDeleteModel(selectedItem);
                      setSelectedModelId(null);
                    }}
                    className="inline-flex items-center gap-1 rounded-lg border border-rose-200 bg-rose-50 px-3 py-1.5 font-medium text-rose-600 hover:bg-rose-100 dark:border-rose-500/30 dark:bg-rose-500/15 dark:text-rose-300"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                    删除计费条目
                  </button>
                ) : (
                  <span className="text-[11px] text-slate-400">当前为渠道路由自动发现模型</span>
                )}
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={() => setSelectedModelId(null)}
                    className="rounded-lg border border-slate-200 px-3.5 py-1.5 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                  >
                    关闭
                  </button>
                  <button
                    type="button"
                    onClick={() => openEditorForItem(selectedItem)}
                    className="inline-flex items-center gap-1 rounded-lg bg-indigo-600 px-3.5 py-1.5 font-semibold text-white hover:bg-indigo-500"
                  >
                    <Pencil className="h-3.5 w-3.5" />
                    编辑配置与绑定
                  </button>
                </div>
              </div>
            </div>
          </div>
        );
      })()}

      {/* Add / Edit Model Metadata, Pricing & External Key Binding Modal */}
      {editor.open && (
        <div className="fixed inset-0 z-[60] flex items-center justify-center bg-slate-900/45 px-4 backdrop-blur-xs dark:bg-black/70">
          <div className="max-h-[92vh] w-full max-w-2xl overflow-y-auto rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-700 dark:bg-[#0f1624]">
            <div className="mb-4 flex items-center justify-between">
              <div>
                <h2 className="text-lg font-semibold text-slate-900 dark:text-white">
                  {editor.isEdit ? `编辑模型「${editor.model}」配置与绑定` : "一站式注册模型并绑定外部 Key"}
                </h2>
                <p className="mt-0.5 text-xs text-slate-500 dark:text-slate-400">
                  配置模型标准名称、计费单价，并同步选择云厂商外部凭证 / 渠道即可直接上线路由。
                </p>
              </div>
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

              {/* Stage 9A Section 2: External Provider Key / Channel Binding */}
              <div className="rounded-xl border border-indigo-200/80 bg-indigo-50/40 p-3.5 dark:border-indigo-500/30 dark:bg-indigo-950/20">
                <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <div className="flex items-center gap-1.5 font-semibold text-slate-900 dark:text-white">
                      <KeySquare className="h-3.5 w-3.5 text-indigo-600 dark:text-indigo-400" />
                      <span>绑定外部厂商 Key / 渠道</span>
                    </div>
                    <p className="text-[11px] text-slate-500 dark:text-slate-400">
                      可直接复用「外部凭证库」里的云厂商 Key，或现场录入新外部 Key 并自动创建路由渠道。
                    </p>
                  </div>
                  <Link href="/credentials" className="text-[11px] font-medium text-indigo-600 hover:underline dark:text-indigo-400">
                    管理外部凭证库 →
                  </Link>
                </div>

                <div className="mb-3 grid grid-cols-2 gap-1.5 sm:grid-cols-4">
                  {[
                    { key: "credential" as const, label: "复用外部凭证库 Key" },
                    { key: "new_credential" as const, label: "现场录入新外部 Key" },
                    { key: "existing_channel" as const, label: "绑定已有渠道" },
                    { key: "none" as const, label: "仅保存模型目录" },
                  ].map((tab) => (
                    <button
                      key={tab.key}
                      type="button"
                      onClick={() => setEditor({ ...editor, binding_mode: tab.key })}
                      className={`rounded-lg border px-2.5 py-1.5 text-[11px] font-medium transition ${
                        editor.binding_mode === tab.key
                          ? "border-indigo-600 bg-indigo-600 text-white shadow-xs"
                          : "border-slate-200 bg-white text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-300"
                      }`}
                    >
                      {tab.label}
                    </button>
                  ))}
                </div>

                {editor.binding_mode === "credential" && (
                  <div className="space-y-2.5">
                    {credentials.length === 0 ? (
                      <div className="rounded-lg border border-dashed border-slate-300 bg-white p-3 text-[11px] text-slate-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-400">
                        外部凭证库暂无记录，请切换到「现场录入新外部 Key」或先前往外部凭证库新建。
                      </div>
                    ) : (
                      <>
                        <div>
                          <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">选择外部云厂商凭证</label>
                          <select
                            value={editor.credential_id}
                            onChange={(e) => setEditor({ ...editor, credential_id: Number(e.target.value) })}
                            className="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                          >
                            {credentials.map((c) => (
                              <option key={c.id} value={c.id}>
                                #{c.id} · {c.name} [{getVendorMeta(c.vendor, c.provider_type).label}] · {c.key_masked || "未设Key"}
                              </option>
                            ))}
                          </select>
                        </div>
                        <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                          <div>
                            <label className="mb-1 block text-slate-700 dark:text-slate-300">新建渠道名称（可选）</label>
                            <input
                              value={editor.channel_name}
                              onChange={(e) => setEditor({ ...editor, channel_name: e.target.value })}
                              placeholder="留空则按 凭证名-模型 自动生成"
                              className="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                            />
                          </div>
                          <div>
                            <label className="mb-1 block text-slate-700 dark:text-slate-300">上游部署名映射（可选）</label>
                            <input
                              value={editor.upstream_model}
                              onChange={(e) => setEditor({ ...editor, upstream_model: e.target.value })}
                              placeholder="如 gpt-4o-eastasia-deploy"
                              className="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 font-mono text-slate-900 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                            />
                          </div>
                        </div>
                      </>
                    )}
                  </div>
                )}

                {editor.binding_mode === "new_credential" && (
                  <div className="space-y-2.5">
                    <div className="flex flex-wrap items-center justify-between gap-1.5 rounded-lg border border-slate-200 bg-white p-2 dark:border-slate-700 dark:bg-[#090d16]">
                      <div className="flex flex-wrap gap-1">
                        {VENDOR_PRESETS.map((p) => (
                          <button
                            key={p.id}
                            type="button"
                            onClick={() => applyNewCredPreset(p.id)}
                            className={`rounded border px-2 py-0.5 text-[10px] font-medium ${
                              editor.vendor === p.vendor
                                ? "border-indigo-500 bg-indigo-50 text-indigo-700 dark:bg-indigo-500/20 dark:text-indigo-200"
                                : "border-slate-200 bg-slate-50 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300"
                            }`}
                          >
                            {p.title}
                          </button>
                        ))}
                      </div>
                      <button
                        type="button"
                        onClick={() => setEditor({ ...editor, base_url: LOCAL_MOCK_URL })}
                        className="text-[10px] font-medium text-indigo-600 hover:underline dark:text-indigo-400"
                      >
                        填充 Mock URL
                      </button>
                    </div>

                    <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                      <div>
                        <label className="mb-1 block text-slate-700 dark:text-slate-300">外部凭证名称</label>
                        <input
                          value={editor.credential_name}
                          onChange={(e) => setEditor({ ...editor, credential_name: e.target.value })}
                          placeholder="如：微软云东亚测试账号"
                          className="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                        />
                      </div>
                      <div>
                        <label className="mb-1 block text-slate-700 dark:text-slate-300">所属云厂商 & 协议</label>
                        <div className="grid grid-cols-2 gap-1.5">
                          <select
                            value={editor.vendor}
                            onChange={(e) => setEditor({ ...editor, vendor: e.target.value })}
                            className="w-full rounded-lg border border-slate-300 bg-white px-2 py-2 text-slate-900 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                          >
                            {(Object.keys(VENDOR_META) as VendorKey[]).map((k) => (
                              <option key={k} value={k}>
                                {VENDOR_META[k].shortLabel}
                              </option>
                            ))}
                          </select>
                          <select
                            value={editor.provider_type}
                            onChange={(e) => setEditor({ ...editor, provider_type: e.target.value })}
                            className="w-full rounded-lg border border-slate-300 bg-white px-2 py-2 text-slate-900 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                          >
                            <option value="openai">openai</option>
                            <option value="azure_openai">azure_openai</option>
                            <option value="anthropic">anthropic</option>
                            <option value="mock">mock</option>
                          </select>
                        </div>
                      </div>
                    </div>

                    <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-3">
                      <div className="sm:col-span-2">
                        <label className="mb-1 block text-slate-700 dark:text-slate-300">上游 Endpoint Base URL *</label>
                        <input
                          required={editor.binding_mode === "new_credential"}
                          value={editor.base_url}
                          onChange={(e) => setEditor({ ...editor, base_url: e.target.value })}
                          className="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 font-mono text-slate-900 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                        />
                      </div>
                      <div>
                        <label className="mb-1 block text-slate-700 dark:text-slate-300">区域 / API 版本</label>
                        <input
                          value={editor.provider_type === "azure_openai" ? editor.api_version : editor.region}
                          onChange={(e) =>
                            editor.provider_type === "azure_openai"
                              ? setEditor({ ...editor, api_version: e.target.value })
                              : setEditor({ ...editor, region: e.target.value })
                          }
                          placeholder={editor.provider_type === "azure_openai" ? "2024-10-21" : "eastasia"}
                          className="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 font-mono text-slate-900 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                        />
                      </div>
                    </div>

                    <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                      <div>
                        <label className="mb-1 block text-slate-700 dark:text-slate-300">外部云厂商 API Key</label>
                        <div className="flex items-center gap-1">
                          <input
                            type={showNewCredKey ? "text" : "password"}
                            value={editor.api_key}
                            onChange={(e) => setEditor({ ...editor, api_key: e.target.value })}
                            placeholder="sk-... / Azure Key / 移动云 AK"
                            className="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 font-mono text-slate-900 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                          />
                          <button
                            type="button"
                            onClick={() => setShowNewCredKey((v) => !v)}
                            className="rounded-lg border border-slate-300 bg-white p-2 text-slate-600 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300"
                          >
                            {showNewCredKey ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                          </button>
                        </div>
                      </div>
                      <div>
                        <label className="mb-1 block text-slate-700 dark:text-slate-300">上游部署名映射（可选）</label>
                        <input
                          value={editor.upstream_model}
                          onChange={(e) => setEditor({ ...editor, upstream_model: e.target.value })}
                          placeholder="如 DeepSeek-R1-Distill-671B"
                          className="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 font-mono text-slate-900 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                        />
                      </div>
                    </div>
                  </div>
                )}

                {editor.binding_mode === "existing_channel" && (
                  <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                    <div>
                      <label className="mb-1 block text-slate-700 dark:text-slate-300">选择已有上游渠道</label>
                      <select
                        value={editor.channel_id}
                        onChange={(e) => setEditor({ ...editor, channel_id: Number(e.target.value) })}
                        className="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                      >
                        {channels.map((ch) => (
                          <option key={ch.id} value={ch.id}>
                            #{ch.id} {ch.name} [{getVendorMeta(ch.vendor, ch.provider_type).label}]
                          </option>
                        ))}
                      </select>
                    </div>
                    <div>
                      <label className="mb-1 block text-slate-700 dark:text-slate-300">上游部署名映射（可选）</label>
                      <input
                        value={editor.upstream_model}
                        onChange={(e) => setEditor({ ...editor, upstream_model: e.target.value })}
                        placeholder="留空则直接透传标准模型名"
                        className="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 font-mono text-slate-900 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                      />
                    </div>
                  </div>
                )}

                {(editor.binding_mode === "credential" || editor.binding_mode === "new_credential") && (
                  <div className="mt-2.5 grid grid-cols-3 gap-2">
                    <div>
                      <label className="mb-1 block text-[11px] text-slate-600 dark:text-slate-400">允许租户分组</label>
                      <input
                        value={editor.tier_groups_text}
                        onChange={(e) => setEditor({ ...editor, tier_groups_text: e.target.value })}
                        className="w-full rounded-lg border border-slate-300 bg-white px-2.5 py-1.5 text-[11px] text-slate-900 outline-none dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                      />
                    </div>
                    <div>
                      <label className="mb-1 block text-[11px] text-slate-600 dark:text-slate-400">优先级</label>
                      <input
                        type="number"
                        value={editor.priority}
                        onChange={(e) => setEditor({ ...editor, priority: Number(e.target.value) })}
                        className="w-full rounded-lg border border-slate-300 bg-white px-2.5 py-1.5 text-[11px] text-slate-900 outline-none dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                      />
                    </div>
                    <div>
                      <label className="mb-1 block text-[11px] text-slate-600 dark:text-slate-400">权重</label>
                      <input
                        type="number"
                        value={editor.weight}
                        onChange={(e) => setEditor({ ...editor, weight: Number(e.target.value) })}
                        className="w-full rounded-lg border border-slate-300 bg-white px-2.5 py-1.5 text-[11px] text-slate-900 outline-none dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                      />
                    </div>
                  </div>
                )}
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
                  {saving
                    ? "保存中..."
                    : editor.binding_mode === "none"
                      ? "保存模型并热更新"
                      : "注册模型并绑定路由"}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Quick Bind Model -> Cloud Channel Modal */}
      {bindModal.open && (
        <div className="fixed inset-0 z-[60] flex items-center justify-center bg-slate-900/45 px-4 backdrop-blur-xs dark:bg-black/70">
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
