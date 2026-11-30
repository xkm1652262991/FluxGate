"use client";

import { useCallback, useEffect, useState } from "react";
import Link from "next/link";
import {
  Activity,
  ArrowRight,
  Check,
  CheckCircle2,
  Cloud,
  Coins,
  Copy,
  DownloadCloud,
  ExternalLink,
  Eye,
  EyeOff,
  KeySquare,
  Layers,
  Pause,
  Play,
  Plus,
  RotateCcw,
  Trash2,
  X,
  XCircle,
} from "lucide-react";

import { AppShell } from "@/components/AppShell";
import { BreakerBadge } from "@/components/BreakerBadge";
import {
  createChannel,
  deleteChannel,
  deleteModelPricing,
  fetchChannelModels,
  listChannelRuntimeStats,
  listChannels,
  listCredentials,
  listModelPricings,
  resetChannelBreaker,
  revealChannelKey,
  testChannel,
  updateChannel,
  upsertModelPricing,
} from "@/lib/api";
import { copyToClipboard } from "@/lib/clipboard";
import { formatMicroQuota } from "@/lib/format";
import type {
  Channel,
  ChannelModelsDiscoverResult,
  ChannelRuntimeStat,
  ChannelTestResult,
  ModelPricing,
  ProviderCredential,
} from "@/lib/types";
import {
  getVendorMeta,
  LOCAL_MOCK_URL,
  normalizeVendorKey,
  VENDOR_PRESETS,
  type VendorPreset,
} from "@/lib/vendors";

interface MappingRow {
  from: string;
  to: string;
}

interface ChannelModalState {
  open: boolean;
  editingId: number | null;
  keySource: "credential" | "inline";
  credentialId: number;
  name: string;
  vendor: string;
  region: string;
  api_version: string;
  provider_type: string;
  base_url: string;
  api_key: string;
  apiKeyTouched: boolean;
  modelsText: string;
  mappingRows: MappingRow[];
  tierGroupsText: string;
  priority: number;
  weight: number;
}

const EMPTY_MODAL: ChannelModalState = {
  open: false,
  editingId: null,
  keySource: "inline",
  credentialId: 0,
  name: "",
  vendor: "openai",
  region: "",
  api_version: "",
  provider_type: "openai",
  base_url: LOCAL_MOCK_URL,
  api_key: "",
  apiKeyTouched: false,
  modelsText: "gpt-4o, gpt-4o-mini",
  mappingRows: [],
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

function mapRecordToRows(rec?: Record<string, string>): MappingRow[] {
  if (!rec) return [];
  return Object.entries(rec).map(([from, to]) => ({ from, to }));
}

function rowsToMapRecord(rows: MappingRow[]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const r of rows) {
    const k = r.from.trim();
    const v = r.to.trim();
    if (k && v) out[k] = v;
  }
  return out;
}

export default function ChannelsPage() {
  const [activeTab, setActiveTab] = useState<"channels" | "pricings">("channels");
  const [vendorFilter, setVendorFilter] = useState<string>("all");
  const [channels, setChannels] = useState<Channel[]>([]);
  const [credentials, setCredentials] = useState<ProviderCredential[]>([]);
  const [statsMap, setStatsMap] = useState<Record<number, ChannelRuntimeStat>>({});
  const [pricings, setPricings] = useState<ModelPricing[]>([]);
  const [autoPoll, setAutoPoll] = useState(true);
  const [modal, setModal] = useState<ChannelModalState>(EMPTY_MODAL);
  const [pricingModal, setPricingModal] = useState<PricingModalState>(EMPTY_PRICING_MODAL);
  const [testingId, setTestingId] = useState<number | null>(null);
  const [testResults, setTestResults] = useState<Record<number, ChannelTestResult>>({});
  const [discoverModal, setDiscoverModal] = useState<ChannelModelsDiscoverResult | null>(null);
  const [discoverLoadingId, setDiscoverLoadingId] = useState<number | null>(null);
  const [copiedChannelId, setCopiedChannelId] = useState<number | null>(null);
  const [copyNotice, setCopyNotice] = useState("");
  const [modalShowKey, setModalShowKey] = useState(false);
  const [modalKeyCopied, setModalKeyCopied] = useState(false);
  const [modalKeyLoading, setModalKeyLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  const loadAll = useCallback(async () => {
    try {
      const [chs, rt, prs, creds] = await Promise.all([
        listChannels(),
        listChannelRuntimeStats(),
        listModelPricings(),
        listCredentials(),
      ]);
      setChannels(chs);
      const map: Record<number, ChannelRuntimeStat> = {};
      for (const s of rt) map[s.channel_id] = s;
      setStatsMap(map);
      setPricings(prs);
      setCredentials(creds);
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

  const applyCredentialSelection = (credId: number) => {
    const cred = credentials.find((c) => c.id === credId);
    if (!cred) {
      setModal((prev) => ({ ...prev, credentialId: credId }));
      return;
    }
    setModal((prev) => ({
      ...prev,
      credentialId: credId,
      vendor: normalizeVendorKey(cred.vendor, cred.provider_type),
      provider_type: cred.provider_type,
      region: cred.region || "",
      api_version: cred.api_version || "",
      base_url: cred.base_url,
    }));
  };

  const applyVendorPreset = (preset: VendorPreset) => {
    setModal((prev) => ({
      ...prev,
      name: prev.editingId ? prev.name : preset.nameTemplate,
      ...(prev.keySource === "inline"
        ? {
            vendor: preset.vendor,
            region: preset.region,
            api_version: preset.api_version,
            provider_type: preset.provider_type,
            base_url: prev.editingId ? prev.base_url : preset.base_url,
          }
        : {}),
      modelsText: preset.models.join(", "),
      mappingRows: mapRecordToRows(preset.model_mapping),
      priority: preset.priority,
    }));
  };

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
      const modelMapping = rowsToMapRecord(modal.mappingRows);

      if (modal.keySource === "credential" && !modal.credentialId) {
        setError("请选择外部凭证库中的一条云厂商凭证，或切换到渠道独立内联密钥");
        setSaving(false);
        return;
      }

      if (modal.editingId === null) {
        await createChannel({
          ...(modal.keySource === "credential" ? { credential_id: modal.credentialId } : {}),
          name: modal.name,
          vendor: modal.vendor,
          region: modal.region.trim(),
          api_version: modal.api_version.trim(),
          provider_type: modal.provider_type,
          base_url: modal.base_url.trim(),
          api_key: modal.keySource === "credential" ? "" : modal.api_key || "sk-mock",
          models,
          model_mapping: modelMapping,
          tier_groups: tierGroups,
          priority: Number(modal.priority),
          weight: Number(modal.weight),
        });
      } else {
        await updateChannel(modal.editingId, {
          credential_id: modal.keySource === "credential" ? modal.credentialId : 0,
          name: modal.name,
          vendor: modal.vendor,
          region: modal.region.trim(),
          api_version: modal.api_version.trim(),
          provider_type: modal.provider_type,
          base_url: modal.base_url.trim(),
          ...(modal.keySource === "inline" && modal.apiKeyTouched && modal.api_key.trim()
            ? { api_key: modal.api_key.trim() }
            : {}),
          models,
          model_mapping: modelMapping,
          tier_groups: tierGroups,
          priority: Number(modal.priority),
          weight: Number(modal.weight),
        });
      }
      setModal(EMPTY_MODAL);
      setModalShowKey(false);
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

  const handleTestChannel = async (ch: Channel) => {
    setTestingId(ch.id);
    setError("");
    try {
      const res = await testChannel(ch.id);
      setTestResults((prev) => ({ ...prev, [ch.id]: res }));
    } catch (err) {
      setError(err instanceof Error ? err.message : `测试渠道 #${ch.id} 失败`);
    } finally {
      setTestingId(null);
    }
  };

  const handleCopyChannelKey = async (ch: Channel) => {
    setError("");
    try {
      const res = await revealChannelKey(ch.id);
      if (!res.api_key) {
        setCopyNotice(`渠道 #${ch.id} (${ch.name}) 未配置上游密钥`);
        setTimeout(() => setCopyNotice(""), 2500);
        return;
      }
      const ok = await copyToClipboard(res.api_key);
      if (!ok) {
        setError("浏览器拒绝写入剪贴板，请点「编辑」后点击眼睛图标查看并手动复制");
        return;
      }
      setCopiedChannelId(ch.id);
      setCopyNotice(`已复制渠道 #${ch.id} (${ch.name}) 上游密钥 (${res.masked_key})`);
      setTimeout(() => setCopiedChannelId((cur) => (cur === ch.id ? null : cur)), 1800);
      setTimeout(() => setCopyNotice(""), 2800);
    } catch (err) {
      setError(err instanceof Error ? err.message : `解密复制渠道 #${ch.id} 密钥失败`);
    }
  };

  const handleModalRevealOrCopy = async (copyAfter: boolean) => {
    setError("");
    let secret = modal.api_key;
    if (!secret && modal.editingId !== null) {
      setModalKeyLoading(true);
      try {
        const res = await revealChannelKey(modal.editingId);
        secret = res.api_key || "";
        if (secret) {
          setModal((prev) => ({ ...prev, api_key: secret }));
        }
      } catch (err) {
        setError(err instanceof Error ? err.message : "解密原密钥失败");
        setModalKeyLoading(false);
        return;
      } finally {
        setModalKeyLoading(false);
      }
    }
    if (copyAfter) {
      if (!secret) {
        setCopyNotice("当前未设置上游密钥");
        setTimeout(() => setCopyNotice(""), 2000);
        return;
      }
      const ok = await copyToClipboard(secret);
      if (ok) {
        setModalKeyCopied(true);
        setTimeout(() => setModalKeyCopied(false), 1800);
      }
      return;
    }
    setModalShowKey((v) => !v);
  };

  const handleOpenDiscover = async (ch: Channel) => {
    setDiscoverLoadingId(ch.id);
    setError("");
    try {
      const res = await fetchChannelModels(ch.id, false);
      setDiscoverModal(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : `拉取渠道 #${ch.id} 模型列表失败`);
    } finally {
      setDiscoverLoadingId(null);
    }
  };

  const handleApplyDiscover = async () => {
    if (!discoverModal) return;
    setSaving(true);
    setError("");
    try {
      const res = await fetchChannelModels(discoverModal.channel_id, true);
      setDiscoverModal(res);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "合并同步模型失败");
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

  const filteredChannels = channels.filter((ch) => {
    if (vendorFilter === "all") return true;
    const vKey = normalizeVendorKey(ch.vendor, ch.provider_type);
    if (vendorFilter === "other") {
      return vKey !== "azure" && vKey !== "cmcc" && vKey !== "private";
    }
    return vKey === vendorFilter;
  });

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
                多云上游渠道、熔断与计费目录
              </h1>
              {clusterSynced && (
                <span className="inline-flex items-center gap-1.5 rounded-full border border-emerald-200 bg-emerald-50 px-2.5 py-0.5 text-[11px] font-medium text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-300">
                  <span className="h-1.5 w-1.5 rounded-full bg-emerald-500 dark:bg-emerald-400" />
                  Redis 集群熔断同步
                </span>
              )}
            </div>
            <p className="text-sm text-slate-500 dark:text-slate-400">
              统一纳管微软云 Azure / 中国移动云 MaaS / 私有云 vLLM 与多协议渠道 · 实时 Peak-EWMA 评分与上游测活同步
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Link
              href="/models"
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 py-2 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-800 dark:bg-[#0f1624] dark:text-slate-300 dark:hover:bg-slate-800"
            >
              <Layers className="h-3.5 w-3.5 text-indigo-600 dark:text-indigo-400" />
              模型管理中心
              <ExternalLink className="h-3 w-3 opacity-60" />
            </Link>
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
                onClick={() => {
                  const firstCred = credentials[0];
                  setModalShowKey(false);
                  setModalKeyCopied(false);
                  setModal({
                    ...EMPTY_MODAL,
                    open: true,
                    keySource: firstCred ? "credential" : "inline",
                    credentialId: firstCred ? firstCred.id : 0,
                    ...(firstCred
                      ? {
                          vendor: normalizeVendorKey(firstCred.vendor, firstCred.provider_type),
                          provider_type: firstCred.provider_type,
                          region: firstCred.region || "",
                          api_version: firstCred.api_version || "",
                          base_url: firstCred.base_url,
                        }
                      : {}),
                  });
                }}
                className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 py-2 text-xs font-semibold text-white shadow-sm hover:bg-indigo-500"
              >
                <Plus className="h-4 w-4" />
                新增云渠道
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
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="inline-flex rounded-xl border border-slate-200 bg-white p-1 text-xs shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
            <button
              type="button"
              onClick={() => setActiveTab("channels")}
              className={`rounded-lg px-4 py-1.5 font-medium transition ${
                activeTab === "channels"
                  ? "bg-indigo-600 text-white"
                  : "text-slate-600 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-200"
              }`}
            >
              上游渠道与熔断器 ({channels.length})
            </button>
            <button
              type="button"
              onClick={() => setActiveTab("pricings")}
              className={`rounded-lg px-4 py-1.5 font-medium transition ${
                activeTab === "pricings"
                  ? "bg-indigo-600 text-white"
                  : "text-slate-600 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-200"
              }`}
            >
              模型计费单价 ({pricings.length})
            </button>
          </div>

          {activeTab === "channels" && (
            <div className="flex flex-wrap items-center gap-1.5 text-xs">
              {[
                { key: "all", label: `全部渠道 (${channels.length})` },
                {
                  key: "azure",
                  label: `微软云 Azure (${channels.filter((c) => normalizeVendorKey(c.vendor, c.provider_type) === "azure").length})`,
                },
                {
                  key: "cmcc",
                  label: `中国移动云 (${channels.filter((c) => normalizeVendorKey(c.vendor, c.provider_type) === "cmcc").length})`,
                },
                {
                  key: "private",
                  label: `私有云 (${channels.filter((c) => normalizeVendorKey(c.vendor, c.provider_type) === "private").length})`,
                },
                {
                  key: "other",
                  label: `OpenAI / Anthropic (${channels.filter((c) => {
                    const k = normalizeVendorKey(c.vendor, c.provider_type);
                    return k !== "azure" && k !== "cmcc" && k !== "private";
                  }).length})`,
                },
              ].map((vf) => (
                <button
                  key={vf.key}
                  type="button"
                  onClick={() => setVendorFilter(vf.key)}
                  className={`rounded-full border px-3 py-1 transition ${
                    vendorFilter === vf.key
                      ? "border-indigo-500 bg-indigo-50 font-medium text-indigo-700 dark:border-indigo-400 dark:bg-indigo-500/20 dark:text-indigo-200"
                      : "border-slate-200 bg-white text-slate-600 hover:bg-slate-50 dark:border-slate-800 dark:bg-[#0f1624] dark:text-slate-400 dark:hover:text-slate-200"
                  }`}
                >
                  {vf.label}
                </button>
              ))}
            </div>
          )}
        </div>

        {error && (
          <div className="rounded-xl border border-rose-200 bg-rose-50 px-4 py-3 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-300">
            {error}
          </div>
        )}
        {copyNotice && (
          <div className="rounded-xl border border-emerald-200 bg-emerald-50 px-4 py-2.5 text-xs text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-300">
            {copyNotice}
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
                    <th className="px-4 py-3 font-medium">渠道与云厂商属性</th>
                    <th className="px-4 py-3 font-medium">模型、映射改写与端点</th>
                    <th className="px-4 py-3 font-medium">优先级 / 权重</th>
                    <th className="px-4 py-3 font-medium">并发</th>
                    <th className="px-4 py-3 font-medium">EWMA 首字/逐字</th>
                    <th className="px-4 py-3 font-medium">P2C 代价</th>
                    <th className="px-4 py-3 font-medium">熔断状态</th>
                    <th className="px-4 py-3 text-right font-medium">运维操作</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-200 tabular-nums dark:divide-slate-800/60">
                  {filteredChannels.length === 0 ? (
                    <tr>
                      <td colSpan={8} className="px-4 py-10 text-center text-slate-500">
                        当前筛选下暂无上游渠道，可点击右上角「新增云渠道」套用微软云 Azure / 中国移动云 / 私有云模板接入。
                      </td>
                    </tr>
                  ) : (
                    filteredChannels.map((ch) => {
                      const st = statsMap[ch.id];
                      const vMeta = getVendorMeta(ch.vendor, ch.provider_type);
                      const probeRes = testResults[ch.id];
                      const mappingEntries = Object.entries(ch.model_mapping || {});
                      return (
                        <tr key={ch.id} className="hover:bg-slate-50 dark:hover:bg-slate-800/30">
                          <td className="px-4 py-3 align-top">
                            <div className="font-semibold text-slate-900 dark:text-white">
                              #{ch.id} {ch.name}
                            </div>
                            <div className="mt-1 flex flex-wrap items-center gap-1">
                              <span className={`inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[10px] font-medium ${vMeta.badgeClass}`}>
                                <Cloud className="h-2.5 w-2.5" />
                                {vMeta.label}
                              </span>
                              {ch.region && (
                                <span className="rounded bg-slate-100 px-1.5 py-0.5 text-[10px] text-slate-600 dark:bg-slate-800 dark:text-slate-300">
                                  {ch.region}
                                </span>
                              )}
                            </div>
                            <div className="mt-1 flex flex-wrap items-center gap-1.5 text-[11px] uppercase tracking-wider text-indigo-600 dark:text-indigo-300">
                              <span>{ch.provider_type}</span>
                              {ch.api_version && (
                                <span className="rounded bg-sky-50 px-1.5 py-0.2 font-mono text-[10px] normal-case text-sky-700 dark:bg-sky-500/15 dark:text-sky-300">
                                  v={ch.api_version}
                                </span>
                              )}
                              {ch.credential_id && ch.credential_name && (
                                <Link
                                  href="/credentials"
                                  className="inline-flex items-center gap-1 rounded border border-indigo-200 bg-indigo-50 px-1.5 py-0.2 text-[10px] font-medium normal-case tracking-normal text-indigo-700 hover:bg-indigo-100 dark:border-indigo-500/30 dark:bg-indigo-500/15 dark:text-indigo-300"
                                >
                                  <KeySquare className="h-2.5 w-2.5" />
                                  外部凭证: {ch.credential_name}
                                </Link>
                              )}
                              {ch.extra_headers && Object.keys(ch.extra_headers).length > 0 && (
                                <span className="rounded bg-slate-100 px-1.5 py-0.2 font-mono text-[10px] normal-case tracking-normal text-slate-600 dark:bg-slate-800 dark:text-slate-300">
                                  +{Object.keys(ch.extra_headers).length} Headers
                                </span>
                              )}
                            </div>
                          </td>
                          <td className="max-w-md px-4 py-3 align-top">
                            <div className="flex flex-wrap gap-1">
                              {ch.models.map((m) => (
                                <span
                                  key={m}
                                  className="rounded bg-slate-100 px-1.5 py-0.5 text-[11px] text-slate-700 ring-1 ring-slate-200/70 dark:bg-slate-800 dark:text-slate-200 dark:ring-0"
                                >
                                  {m}
                                </span>
                              ))}
                            </div>
                            {mappingEntries.length > 0 && (
                              <div className="mt-1.5 flex flex-wrap gap-1">
                                {mappingEntries.map(([from, to]) => (
                                  <span
                                    key={from}
                                    className="inline-flex items-center gap-1 rounded bg-amber-50 px-1.5 py-0.5 font-mono text-[10px] text-amber-700 ring-1 ring-amber-200 dark:bg-amber-500/15 dark:text-amber-300 dark:ring-amber-500/30"
                                  >
                                    <span>{from}</span>
                                    <ArrowRight className="h-2.5 w-2.5" />
                                    <span className="font-semibold">{to}</span>
                                  </span>
                                ))}
                              </div>
                            )}
                            <div className="mt-1 font-mono text-[11px] text-slate-500">{ch.base_url}</div>
                          </td>
                          <td className="px-4 py-3 align-top text-slate-700 dark:text-slate-300">
                            P{ch.priority} / W{ch.weight}
                          </td>
                          <td className="px-4 py-3 align-top font-medium text-slate-800 dark:text-slate-200">
                            {st ? st.inflight : 0}
                          </td>
                          <td className="px-4 py-3 align-top text-slate-700 dark:text-slate-300">
                            {st ? `${st.ewma_ttft_ms.toFixed(0)}ms / ${st.ewma_tpot_ms.toFixed(1)}ms` : "-"}
                          </td>
                          <td className="px-4 py-3 align-top font-mono text-slate-800 dark:text-slate-200">
                            {st ? st.cost_score.toFixed(2) : "-"}
                          </td>
                          <td className="px-4 py-3 align-top">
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
                          <td className="px-4 py-3 text-right align-top">
                            <div className="inline-flex flex-wrap items-center justify-end gap-1.5">
                              <button
                                type="button"
                                disabled={testingId === ch.id}
                                onClick={() => void handleTestChannel(ch)}
                                title="向该渠道发送实时连通性探测"
                                className="inline-flex items-center gap-1 rounded border border-emerald-200 bg-emerald-50 px-2 py-1 text-[11px] font-medium text-emerald-700 hover:bg-emerald-100 disabled:opacity-50 dark:border-emerald-500/30 dark:bg-emerald-500/15 dark:text-emerald-300 dark:hover:bg-emerald-500/25"
                              >
                                <Activity className={`h-3 w-3 ${testingId === ch.id ? "animate-pulse" : ""}`} />
                                {testingId === ch.id ? "测活中" : "测活"}
                              </button>
                              <button
                                type="button"
                                disabled={discoverLoadingId === ch.id}
                                onClick={() => void handleOpenDiscover(ch)}
                                title="从上游 /v1/models 拉取可用模型"
                                className="inline-flex items-center gap-1 rounded border border-indigo-200 bg-indigo-50 px-2 py-1 text-[11px] font-medium text-indigo-700 hover:bg-indigo-100 disabled:opacity-50 dark:border-indigo-500/30 dark:bg-indigo-500/15 dark:text-indigo-300 dark:hover:bg-indigo-500/25"
                              >
                                <DownloadCloud className="h-3 w-3" />
                                同步模型
                              </button>
                              <button
                                type="button"
                                onClick={() => void handleCopyChannelKey(ch)}
                                title="解密并复制该渠道的上游 API 密钥"
                                className="inline-flex items-center gap-1 rounded border border-slate-200 bg-white px-2 py-1 text-[11px] font-medium text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800/80 dark:text-slate-200 dark:hover:bg-slate-700"
                              >
                                {copiedChannelId === ch.id ? (
                                  <Check className="h-3 w-3 text-emerald-600 dark:text-emerald-400" />
                                ) : (
                                  <Copy className="h-3 w-3" />
                                )}
                                {copiedChannelId === ch.id ? "已复制" : "复制密钥"}
                              </button>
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
                                onClick={() => {
                                  setModalShowKey(false);
                                  setModalKeyCopied(false);
                                  setModal({
                                    open: true,
                                    editingId: ch.id,
                                    keySource: ch.credential_id ? "credential" : "inline",
                                    credentialId: ch.credential_id || credentials[0]?.id || 0,
                                    name: ch.name,
                                    vendor: normalizeVendorKey(ch.vendor, ch.provider_type),
                                    region: ch.region || "",
                                    api_version: ch.api_version || "",
                                    provider_type: ch.provider_type,
                                    base_url: ch.base_url,
                                    api_key: "",
                                    apiKeyTouched: false,
                                    modelsText: ch.models.join(", "),
                                    mappingRows: mapRecordToRows(ch.model_mapping),
                                    tierGroupsText: (ch.tier_groups || ["default"]).join(", "),
                                    priority: ch.priority,
                                    weight: ch.weight,
                                  });
                                }}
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
                            {probeRes && (
                              <div
                                className={`mt-2 inline-flex max-w-xs items-center gap-1.5 rounded-lg border px-2.5 py-1 text-left text-[11px] ${
                                  probeRes.success
                                    ? "border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-300"
                                    : "border-rose-200 bg-rose-50 text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-300"
                                }`}
                              >
                                {probeRes.success ? (
                                  <CheckCircle2 className="h-3.5 w-3.5 shrink-0" />
                                ) : (
                                  <XCircle className="h-3.5 w-3.5 shrink-0" />
                                )}
                                <span className="truncate" title={probeRes.probe_target}>
                                  {probeRes.message}
                                </span>
                              </div>
                            )}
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

      {/* Add / Edit Multi-Cloud Channel Modal */}
      {modal.open && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 px-4 backdrop-blur-xs dark:bg-black/70">
          <div className="max-h-[92vh] w-full max-w-2xl overflow-y-auto rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-700 dark:bg-[#0f1624]">
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-lg font-semibold text-slate-900 dark:text-white">
                {modal.editingId ? `编辑上游渠道 #${modal.editingId}` : "新增多云上游渠道"}
              </h2>
              <button
                type="button"
                onClick={() => setModal(EMPTY_MODAL)}
                className="text-slate-400 hover:text-slate-700 dark:hover:text-white"
              >
                <X className="h-5 w-5" />
              </button>
            </div>

            {/* Cloud Vendor One-Click Presets */}
            <div className="mb-4 rounded-xl border border-slate-200 bg-slate-50/80 p-3 dark:border-slate-800 dark:bg-[#090d16]">
              <div className="mb-2 text-[11px] font-semibold text-slate-600 dark:text-slate-300">
                一键套用云厂商接入模板（自动填充协议、API 版本与典型模型映射）
              </div>
              <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
                {VENDOR_PRESETS.map((preset) => {
                  const selected = modal.vendor === preset.vendor && modal.provider_type === preset.provider_type;
                  return (
                    <button
                      key={preset.id}
                      type="button"
                      onClick={() => applyVendorPreset(preset)}
                      className={`rounded-lg border px-2.5 py-2 text-left transition ${
                        selected
                          ? "border-indigo-500 bg-indigo-50 ring-1 ring-indigo-500/30 dark:border-indigo-400 dark:bg-indigo-500/20"
                          : "border-slate-200 bg-white hover:border-indigo-300 dark:border-slate-700 dark:bg-[#0f1624] dark:hover:border-indigo-500/50"
                      }`}
                    >
                      <div className="text-xs font-semibold text-slate-900 dark:text-white">{preset.title}</div>
                      <div className="mt-0.5 text-[10px] text-slate-500 dark:text-slate-400">{preset.subtitle}</div>
                    </button>
                  );
                })}
              </div>
            </div>

            <form onSubmit={handleSave} className="space-y-3.5 text-xs">
              <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                <div className="sm:col-span-2">
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">渠道名称</label>
                  <input
                    required
                    value={modal.name}
                    onChange={(e) => setModal({ ...modal, name: e.target.value })}
                    placeholder="如 微软云 Azure-东亚池"
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                  />
                </div>
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">云厂商标签</label>
                  <select
                    value={modal.vendor}
                    onChange={(e) => setModal({ ...modal, vendor: e.target.value })}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                  >
                    <option value="azure">微软云 Azure</option>
                    <option value="cmcc">中国移动云</option>
                    <option value="private">私有云集群</option>
                    <option value="openai">OpenAI</option>
                    <option value="anthropic">Anthropic</option>
                    <option value="deepseek">DeepSeek</option>
                    <option value="openai_compat">OpenAI 兼容</option>
                  </select>
                </div>
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">区域 / 资源池</label>
                  <input
                    value={modal.region}
                    onChange={(e) => setModal({ ...modal, region: e.target.value })}
                    placeholder="eastasia / 呼和浩特池"
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                  />
                </div>
              </div>

              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">底层通信协议 (Adaptor)</label>
                  <select
                    value={modal.provider_type}
                    onChange={(e) => {
                      const nextProto = e.target.value;
                      setModal({
                        ...modal,
                        provider_type: nextProto,
                        api_version: nextProto === "azure_openai" && !modal.api_version ? "2024-10-21" : modal.api_version,
                      });
                    }}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                  >
                    <option value="openai">openai (标准 OpenAI / 移动云 / vLLM)</option>
                    <option value="azure_openai">azure_openai (微软云 Deployment + api-key)</option>
                    <option value="anthropic">anthropic (Claude 原生 Messages)</option>
                    <option value="mock">mock (本地模拟上游)</option>
                  </select>
                </div>
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">
                    API Version {modal.provider_type === "azure_openai" ? "(Azure 必填)" : "(可选)"}
                  </label>
                  <input
                    value={modal.api_version}
                    onChange={(e) => setModal({ ...modal, api_version: e.target.value })}
                    placeholder={modal.provider_type === "azure_openai" ? "2024-10-21" : "非 Azure 留空即可"}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 font-mono text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                  />
                </div>
              </div>

              <div>
                <div className="mb-1 flex items-center justify-between">
                  <label className="font-medium text-slate-700 dark:text-slate-300">接口地址 (Base URL)</label>
                  <button
                    type="button"
                    onClick={() => setModal({ ...modal, base_url: LOCAL_MOCK_URL })}
                    className="text-[11px] font-medium text-indigo-600 hover:underline dark:text-indigo-400"
                  >
                    填入本地联调 Mock 地址 ({LOCAL_MOCK_URL})
                  </button>
                </div>
                <input
                  required
                  value={modal.base_url}
                  onChange={(e) => setModal({ ...modal, base_url: e.target.value })}
                  className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 font-mono text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                />
              </div>

              {/* Stage 9A: Credential Vault Reference vs Inline Key */}
              <div className="rounded-xl border border-indigo-200/80 bg-indigo-50/40 p-3 dark:border-indigo-500/30 dark:bg-indigo-950/20">
                <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                  <span className="font-medium text-slate-800 dark:text-slate-100">外部访问密钥来源</span>
                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      onClick={() => {
                        const firstCredId = modal.credentialId || credentials[0]?.id || 0;
                        setModal((prev) => ({ ...prev, keySource: "credential", credentialId: firstCredId }));
                        if (firstCredId) applyCredentialSelection(firstCredId);
                      }}
                      className={`rounded-lg border px-2.5 py-1 text-[11px] font-medium transition ${
                        modal.keySource === "credential"
                          ? "border-indigo-600 bg-indigo-600 text-white"
                          : "border-slate-200 bg-white text-slate-600 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-300"
                      }`}
                    >
                      引用外部凭证库
                    </button>
                    <button
                      type="button"
                      onClick={() => setModal((prev) => ({ ...prev, keySource: "inline" }))}
                      className={`rounded-lg border px-2.5 py-1 text-[11px] font-medium transition ${
                        modal.keySource === "inline"
                          ? "border-indigo-600 bg-indigo-600 text-white"
                          : "border-slate-200 bg-white text-slate-600 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-300"
                      }`}
                    >
                      渠道独立内联密钥
                    </button>
                  </div>
                </div>

                {modal.keySource === "credential" ? (
                  credentials.length === 0 ? (
                    <div className="rounded-lg border border-dashed border-slate-300 bg-white p-2.5 text-[11px] text-slate-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-400">
                      外部凭证库暂无记录，请{" "}
                      <Link href="/credentials" className="font-medium text-indigo-600 underline dark:text-indigo-400">
                        前往外部凭证库新建
                      </Link>{" "}
                      或切换为「渠道独立内联密钥」。
                    </div>
                  ) : (
                    <div className="space-y-2">
                      <select
                        value={modal.credentialId}
                        onChange={(e) => applyCredentialSelection(Number(e.target.value))}
                        className="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-slate-900 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                      >
                        {credentials.map((c) => (
                          <option key={c.id} value={c.id}>
                            #{c.id} · {c.name} [{getVendorMeta(c.vendor, c.provider_type).label}] · {c.key_masked || "未设Key"}
                          </option>
                        ))}
                      </select>
                      {(() => {
                        const sel = credentials.find((c) => c.id === modal.credentialId);
                        if (!sel) return null;
                        const headerCount = Object.keys(sel.extra_headers || {}).length;
                        return (
                          <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-slate-200 bg-white px-3 py-2 text-[11px] text-slate-600 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-300">
                            <span>
                              托管密钥：<code className="font-mono text-slate-800 dark:text-slate-100">{sel.key_masked || "未设置"}</code>
                              {headerCount > 0 ? ` · 附带 ${headerCount} 个自定义请求头` : ""}
                            </span>
                            <Link href="/credentials" className="font-medium text-indigo-600 hover:underline dark:text-indigo-400">
                              管理凭证密钥 →
                            </Link>
                          </div>
                        );
                      })()}
                    </div>
                  )
                ) : (
                  <div>
                    <div className="mb-1 flex items-center justify-between">
                      <label className="font-medium text-slate-700 dark:text-slate-300">
                        上游访问密钥 {modal.editingId ? "（留空则保持原加密密钥不变）" : "（AES-256-GCM 落库加密）"}
                      </label>
                      <div className="flex items-center gap-2">
                        <button
                          type="button"
                          disabled={modalKeyLoading}
                          onClick={() => void handleModalRevealOrCopy(false)}
                          className="inline-flex items-center gap-1 text-[11px] font-medium text-indigo-600 hover:underline dark:text-indigo-400"
                        >
                          {modalShowKey ? <EyeOff className="h-3 w-3" /> : <Eye className="h-3 w-3" />}
                          {modalKeyLoading ? "解密中..." : modalShowKey ? "隐藏密钥" : "显示原密钥"}
                        </button>
                        <button
                          type="button"
                          disabled={modalKeyLoading}
                          onClick={() => void handleModalRevealOrCopy(true)}
                          className="inline-flex items-center gap-1 text-[11px] font-medium text-emerald-600 hover:underline dark:text-emerald-400"
                        >
                          {modalKeyCopied ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />}
                          {modalKeyCopied ? "已复制" : "复制密钥"}
                        </button>
                      </div>
                    </div>
                    <input
                      type={modalShowKey ? "text" : "password"}
                      value={modal.api_key}
                      onChange={(e) => setModal({ ...modal, api_key: e.target.value, apiKeyTouched: true })}
                      placeholder={modal.provider_type === "azure_openai" ? "Azure api-key（演示可留空或填 sk-azure）" : "sk-..."}
                      className="w-full rounded-lg border border-slate-300 bg-white px-3 py-2 font-mono text-slate-900 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                    />
                  </div>
                )}
              </div>

              <div>
                <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">对外开放模型列表（英文逗号分隔）</label>
                <input
                  required
                  value={modal.modelsText}
                  onChange={(e) => setModal({ ...modal, modelsText: e.target.value })}
                  className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 font-mono text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                />
              </div>

              {/* Visual Model Mapping Editor */}
              <div className="rounded-xl border border-slate-200 bg-slate-50/70 p-3 dark:border-slate-800 dark:bg-[#090d16]">
                <div className="mb-2 flex items-center justify-between">
                  <div>
                    <div className="font-medium text-slate-700 dark:text-slate-200">模型别名映射 (model_mapping)</div>
                    <div className="text-[10px] text-slate-500 dark:text-slate-400">
                      将业务侧标准模型名自动重写为微软云 Deployment ID、移动云推理 ID 或私有云 HuggingFace 权重路径
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={() => setModal({ ...modal, mappingRows: [...modal.mappingRows, { from: "", to: "" }] })}
                    className="inline-flex items-center gap-1 rounded border border-indigo-200 bg-white px-2 py-1 text-[11px] font-medium text-indigo-600 hover:bg-indigo-50 dark:border-indigo-500/40 dark:bg-[#0f1624] dark:text-indigo-300"
                  >
                    <Plus className="h-3 w-3" />
                    添加映射行
                  </button>
                </div>
                {modal.mappingRows.length === 0 ? (
                  <div className="text-[11px] text-slate-400">当前无映射条目（默认透传原始请求模型名）。</div>
                ) : (
                  <div className="space-y-2">
                    {modal.mappingRows.map((row, idx) => (
                      <div key={idx} className="flex items-center gap-2">
                        <input
                          value={row.from}
                          onChange={(e) => {
                            const next = [...modal.mappingRows];
                            next[idx] = { ...next[idx], from: e.target.value };
                            setModal({ ...modal, mappingRows: next });
                          }}
                          placeholder="对外标准名 (如 gpt-4o)"
                          className="w-5/12 rounded-lg border border-slate-300 bg-white px-2.5 py-1.5 font-mono text-[11px] text-slate-900 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#0f1624] dark:text-slate-100"
                        />
                        <ArrowRight className="h-3.5 w-3.5 shrink-0 text-slate-400" />
                        <input
                          value={row.to}
                          onChange={(e) => {
                            const next = [...modal.mappingRows];
                            next[idx] = { ...next[idx], to: e.target.value };
                            setModal({ ...modal, mappingRows: next });
                          }}
                          placeholder="上游部署名 / 内部ID"
                          className="flex-1 rounded-lg border border-slate-300 bg-white px-2.5 py-1.5 font-mono text-[11px] text-slate-900 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#0f1624] dark:text-slate-100"
                        />
                        <button
                          type="button"
                          onClick={() => {
                            const next = modal.mappingRows.filter((_, i) => i !== idx);
                            setModal({ ...modal, mappingRows: next });
                          }}
                          className="rounded p-1 text-rose-500 hover:bg-rose-50 dark:hover:bg-rose-500/15"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    ))}
                  </div>
                )}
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

      {/* Discover / Sync Upstream Models Modal */}
      {discoverModal && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 px-4 backdrop-blur-xs dark:bg-black/70">
          <div className="w-full max-w-xl rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-700 dark:bg-[#0f1624]">
            <div className="mb-3 flex items-center justify-between">
              <h2 className="text-lg font-semibold text-slate-900 dark:text-white">
                同步上游模型 · #{discoverModal.channel_id} {discoverModal.channel_name}
              </h2>
              <button
                type="button"
                onClick={() => setDiscoverModal(null)}
                className="text-slate-400 hover:text-slate-700 dark:hover:text-white"
              >
                <X className="h-5 w-5" />
              </button>
            </div>
            <p className="mb-3 text-xs text-slate-600 dark:text-slate-400">{discoverModal.message}</p>
            <div className="max-h-72 overflow-y-auto rounded-xl border border-slate-200 bg-slate-50 p-3 dark:border-slate-800 dark:bg-[#090d16]">
              <div className="flex flex-wrap gap-1.5">
                {discoverModal.models.map((m) => {
                  const isAdded = (discoverModal.added_models || []).includes(m);
                  return (
                    <span
                      key={m}
                      className={`inline-flex items-center gap-1 rounded px-2 py-1 font-mono text-[11px] ${
                        isAdded
                          ? "border border-emerald-300 bg-emerald-50 font-semibold text-emerald-700 dark:border-emerald-500/40 dark:bg-emerald-500/15 dark:text-emerald-300"
                          : "border border-slate-200 bg-white text-slate-600 dark:border-slate-700 dark:bg-[#0f1624] dark:text-slate-300"
                      }`}
                    >
                      {m}
                      {isAdded && <span className="text-[10px]">+新增</span>}
                    </span>
                  );
                })}
              </div>
            </div>
            <div className="mt-4 flex justify-end gap-2 text-xs">
              <button
                type="button"
                onClick={() => setDiscoverModal(null)}
                className="rounded-lg border border-slate-200 px-4 py-2 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
              >
                关闭
              </button>
              {!discoverModal.applied && (discoverModal.added_models || []).length > 0 && (
                <button
                  type="button"
                  disabled={saving}
                  onClick={() => void handleApplyDiscover()}
                  className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
                >
                  {saving ? "写入中..." : `合并 ${(discoverModal.added_models || []).length} 个新增模型到渠道`}
                </button>
              )}
            </div>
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
