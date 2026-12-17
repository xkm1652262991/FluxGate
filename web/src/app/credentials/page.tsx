"use client";

import Link from "next/link";
import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Activity,
  AlertTriangle,
  Check,
  Copy,
  DownloadCloud,
  ExternalLink,
  Eye,
  EyeOff,
  KeySquare,
  Layers,
  Network,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  ShieldCheck,
  Sparkles,
  Trash2,
  X,
} from "lucide-react";

import { AppShell } from "@/components/AppShell";
import {
  createCredential,
  deleteCredential,
  ensureDefaultPricings,
  fetchCredentialModels,
  listCredentials,
  revealCredential,
  testCredential,
  updateCredential,
} from "@/lib/api";
import { copyToClipboard } from "@/lib/clipboard";
import type { ChannelModelsDiscoverResult, ChannelTestResult, ProviderCredential } from "@/lib/types";
import { getVendorMeta, LOCAL_MOCK_URL, VENDOR_META, VENDOR_PRESETS, type VendorKey } from "@/lib/vendors";

const CARD = "rounded-xl border border-slate-200 bg-white dark:border-slate-800 dark:bg-[#0f1624]";
const INPUT =
  "w-full rounded-lg border border-slate-300 bg-white px-3 py-2 text-xs text-slate-900 placeholder:text-slate-400 focus:border-indigo-500 focus:outline-none dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100";

interface HeaderPair {
  key: string;
  value: string;
}

interface CredentialFormState {
  id: number | null;
  name: string;
  vendor: string;
  provider_type: string;
  region: string;
  api_version: string;
  base_url: string;
  api_key: string;
  extra_headers: HeaderPair[];
  status: number;
  remark: string;
}

const EMPTY_FORM: CredentialFormState = {
  id: null,
  name: "",
  vendor: "azure",
  provider_type: "azure_openai",
  region: "eastasia",
  api_version: "2024-10-21",
  base_url: LOCAL_MOCK_URL,
  api_key: "",
  extra_headers: [],
  status: 1,
  remark: "",
};

function pairsToRecord(pairs: HeaderPair[]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const row of pairs) {
    const k = row.key.trim();
    const v = row.value.trim();
    if (!k) continue;
    const lower = k.toLowerCase();
    if (lower === "host" || lower === "content-length") continue;
    out[k] = v;
  }
  return out;
}

export default function CredentialsPage() {
  const [items, setItems] = useState<ProviderCredential[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [banner, setBanner] = useState<{ ok: boolean; text: string } | null>(null);

  const [query, setQuery] = useState("");
  const [vendorFilter, setVendorFilter] = useState<string>("all");

  const [revealedKeys, setRevealedKeys] = useState<Record<number, string>>({});
  const [revealingId, setRevealingId] = useState<number | null>(null);
  const [copiedId, setCopiedId] = useState<number | null>(null);

  const [testingId, setTestingId] = useState<number | null>(null);
  const [testResults, setTestResults] = useState<Record<number, ChannelTestResult>>({});
  const [probingModelsId, setProbingModelsId] = useState<number | null>(null);
  const [modelsModal, setModelsModal] = useState<ChannelModelsDiscoverResult | null>(null);
  const [modelsQuery, setModelsQuery] = useState("");
  const [modelsFilter, setModelsFilter] = useState<"all" | "added" | "bound" | "unpriced">("all");
  const [creatingPricings, setCreatingPricings] = useState(false);

  const [modalOpen, setModalOpen] = useState(false);
  const [form, setForm] = useState<CredentialFormState>(EMPTY_FORM);
  const [showModalKey, setShowModalKey] = useState(false);
  const [modalCopied, setModalCopied] = useState(false);
  const [saving, setSaving] = useState(false);
  const [modalError, setModalError] = useState<string | null>(null);

  const loadAll = useCallback(async () => {
    setLoading(true);
    try {
      const list = await listCredentials();
      setItems(list);
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const stats = useMemo(() => {
    const enabledCount = items.filter((c) => c.status === 1).length;
    const totalChannels = items.reduce((acc, c) => acc + (c.channel_count || 0), 0);
    const uniqueModels = new Set<string>();
    const vendors = new Set<string>();
    for (const c of items) {
      vendors.add(c.vendor || "openai_compat");
      for (const m of c.bound_models || []) {
        uniqueModels.add(m);
      }
    }
    return {
      total: items.length,
      enabledCount,
      disabledCount: items.length - enabledCount,
      totalChannels,
      uniqueModelCount: uniqueModels.size,
      vendorCount: vendors.size,
    };
  }, [items]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    return items.filter((c) => {
      if (vendorFilter !== "all" && getVendorMeta(c.vendor, c.provider_type).key !== vendorFilter) {
        return false;
      }
      if (!q) return true;
      return (
        c.name.toLowerCase().includes(q) ||
        (c.region || "").toLowerCase().includes(q) ||
        c.base_url.toLowerCase().includes(q) ||
        (c.remark || "").toLowerCase().includes(q) ||
        (c.bound_models || []).some((m) => m.toLowerCase().includes(q))
      );
    });
  }, [items, query, vendorFilter]);

  function openNewModal() {
    setForm({ ...EMPTY_FORM, extra_headers: [] });
    setShowModalKey(false);
    setModalCopied(false);
    setModalError(null);
    setModalOpen(true);
  }

  function openEditModal(c: ProviderCredential) {
    const pairs: HeaderPair[] = Object.entries(c.extra_headers || {}).map(([key, value]) => ({ key, value }));
    setForm({
      id: c.id,
      name: c.name,
      vendor: c.vendor || getVendorMeta(c.vendor, c.provider_type).key,
      provider_type: c.provider_type,
      region: c.region || "",
      api_version: c.api_version || "",
      base_url: c.base_url,
      api_key: "",
      extra_headers: pairs,
      status: c.status,
      remark: c.remark || "",
    });
    setShowModalKey(false);
    setModalCopied(false);
    setModalError(null);
    setModalOpen(true);
  }

  function applyPreset(presetKey: VendorKey) {
    const preset = VENDOR_PRESETS.find((p) => p.id === presetKey);
    if (!preset) return;
    setForm((prev) => ({
      ...prev,
      name: prev.id ? prev.name : `${preset.nameTemplate}凭证`,
      vendor: preset.vendor,
      provider_type: preset.provider_type,
      region: preset.region,
      api_version: preset.api_version,
      base_url: preset.base_url,
    }));
  }

  async function handleToggleReveal(id: number) {
    if (revealedKeys[id] !== undefined) {
      setRevealedKeys((prev) => {
        const next = { ...prev };
        delete next[id];
        return next;
      });
      return;
    }
    setRevealingId(id);
    try {
      const res = await revealCredential(id);
      setRevealedKeys((prev) => ({ ...prev, [id]: res.api_key }));
    } catch (err) {
      setBanner({ ok: false, text: `读取外部凭证密钥失败: ${err instanceof Error ? err.message : String(err)}` });
    } finally {
      setRevealingId(null);
    }
  }

  async function handleCopyCredentialKey(id: number) {
    try {
      let secret = revealedKeys[id];
      if (secret === undefined) {
        const res = await revealCredential(id);
        secret = res.api_key;
        setRevealedKeys((prev) => ({ ...prev, [id]: res.api_key }));
      }
      if (!secret) {
        setBanner({ ok: false, text: "该凭证未配置外部密钥（空 Key 占位）" });
        return;
      }
      const ok = await copyToClipboard(secret);
      if (ok) {
        setCopiedId(id);
        setTimeout(() => setCopiedId((curr) => (curr === id ? null : curr)), 2000);
      }
    } catch (err) {
      setBanner({ ok: false, text: `复制失败: ${err instanceof Error ? err.message : String(err)}` });
    }
  }

  async function handleTestCredential(c: ProviderCredential) {
    setTestingId(c.id);
    try {
      const sampleModel = c.bound_models?.[0] || undefined;
      const res = await testCredential(c.id, sampleModel);
      setTestResults((prev) => ({ ...prev, [c.id]: res }));
    } catch (err) {
      setBanner({ ok: false, text: `凭证测活失败: ${err instanceof Error ? err.message : String(err)}` });
    } finally {
      setTestingId(null);
    }
  }

  async function handleFetchCredentialModels(c: ProviderCredential) {
    setProbingModelsId(c.id);
    try {
      const res = await fetchCredentialModels(c.id);
      setModelsModal(res);
      setModelsQuery("");
      setModelsFilter("all");
    } catch (err) {
      setBanner({ ok: false, text: `探测凭证可用模型失败: ${err instanceof Error ? err.message : String(err)}` });
    } finally {
      setProbingModelsId(null);
    }
  }

  async function handleEnsureUnpricedFromModal() {
    const targets = modelsModal?.unpriced_models || [];
    if (targets.length === 0) return;
    setCreatingPricings(true);
    try {
      const res = await ensureDefaultPricings(targets);
      setBanner({ ok: true, text: res.message });
      setModelsModal((prev) => (prev ? { ...prev, unpriced_models: [] } : null));
    } catch (err) {
      setBanner({ ok: false, text: `补录默认计费失败: ${err instanceof Error ? err.message : String(err)}` });
    } finally {
      setCreatingPricings(false);
    }
  }

  async function handleToggleStatus(c: ProviderCredential) {
    const nextStatus = c.status === 1 ? 2 : 1;
    try {
      await updateCredential(c.id, { status: nextStatus });
      setBanner({
        ok: true,
        text: `外部凭证「${c.name}」已${nextStatus === 1 ? "启用" : "停用"}（所有关联渠道同步生效）`,
      });
      await loadAll();
    } catch (err) {
      setBanner({ ok: false, text: err instanceof Error ? err.message : String(err) });
    }
  }

  async function handleDelete(c: ProviderCredential) {
    try {
      await deleteCredential(c.id);
      setBanner({ ok: true, text: `已删除外部凭证「${c.name}」` });
      await loadAll();
    } catch (err) {
      setBanner({ ok: false, text: `删除受限: ${err instanceof Error ? err.message : String(err)}` });
    }
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    setSaving(true);
    setModalError(null);
    try {
      const headersRecord = pairsToRecord(form.extra_headers);
      if (form.id === null) {
        if (!form.api_key.trim()) {
          setModalError("新建外部凭证时请输入云厂商 / 模型平台 API Key");
          setSaving(false);
          return;
        }
        await createCredential({
          name: form.name.trim(),
          vendor: form.vendor.trim(),
          provider_type: form.provider_type.trim(),
          region: form.region.trim(),
          base_url: form.base_url.trim(),
          api_version: form.api_version.trim(),
          api_key: form.api_key.trim(),
          extra_headers: headersRecord,
          status: form.status,
          remark: form.remark.trim(),
        });
        setBanner({ ok: true, text: `外部凭证「${form.name.trim()}」创建成功，可在模型注册与渠道管理中直接绑定` });
      } else {
        await updateCredential(form.id, {
          name: form.name.trim(),
          vendor: form.vendor.trim(),
          provider_type: form.provider_type.trim(),
          region: form.region.trim(),
          base_url: form.base_url.trim(),
          api_version: form.api_version.trim(),
          ...(form.api_key.trim() ? { api_key: form.api_key.trim() } : {}),
          extra_headers: headersRecord,
          status: form.status,
          remark: form.remark.trim(),
        });
        if (form.api_key.trim()) {
          const updatedId = form.id;
          setRevealedKeys((prev) => {
            const next = { ...prev };
            delete next[updatedId];
            return next;
          });
        }
        setBanner({
          ok: true,
          text: `外部凭证「${form.name.trim()}」已更新，已自动同步密钥与认证配置至关联上游渠道`,
        });
      }
      setModalOpen(false);
      await loadAll();
    } catch (err) {
      setModalError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  }

  return (
    <AppShell>
      <div className="mb-6 flex flex-wrap items-center justify-between gap-4">
        <div>
          <div className="flex items-center gap-2">
            <h1 className="text-2xl font-bold tracking-tight text-slate-900 dark:text-white">外部凭证库（Provider Credentials）</h1>
            <span className="rounded-full border border-indigo-200 bg-indigo-50 px-2.5 py-0.5 text-[11px] font-medium text-indigo-700 dark:border-indigo-500/30 dark:bg-indigo-500/15 dark:text-indigo-300">
              密钥集中托管 · 改一处全链路同步
            </span>
          </div>
          <p className="mt-1 text-sm text-slate-500 dark:text-slate-400">
            集中保管微软云 Azure、中国移动云 MaaS、私有云及 OpenAI/Anthropic 外部 API Key 与扩展认证头；支持加密明文查看、测活探测及被引用删除保护。
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <button
            type="button"
            onClick={() => void loadAll()}
            className="flex items-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 py-2 text-xs text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-800/80 dark:text-slate-200 dark:hover:bg-slate-700"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${loading ? "animate-spin" : ""}`} />
            刷新列表
          </button>
          <button
            type="button"
            onClick={openNewModal}
            className="flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 py-2 text-xs font-semibold text-white shadow-sm hover:bg-indigo-500"
          >
            <Plus className="h-3.5 w-3.5" />
            新建外部凭证
          </button>
        </div>
      </div>

      {/* KPI Summary Cards */}
      <div className="mb-5 grid grid-cols-2 gap-3 lg:grid-cols-4">
        <div className={`${CARD} p-4`}>
          <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
            <span>外部凭证总数</span>
            <KeySquare className="h-4 w-4 text-indigo-500" />
          </div>
          <div className="mt-2 flex items-baseline gap-2">
            <span className="text-2xl font-bold text-slate-900 dark:text-white">{stats.total}</span>
            <span className="text-xs text-slate-500 dark:text-slate-400">覆盖 {stats.vendorCount} 家云厂商</span>
          </div>
        </div>

        <div className={`${CARD} p-4`}>
          <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
            <span>启用中凭证</span>
            <ShieldCheck className="h-4 w-4 text-emerald-500" />
          </div>
          <div className="mt-2 flex items-baseline gap-2">
            <span className="text-2xl font-bold text-emerald-600 dark:text-emerald-400">{stats.enabledCount}</span>
            <span className="text-xs text-slate-500 dark:text-slate-400">停用 {stats.disabledCount}</span>
          </div>
        </div>

        <div className={`${CARD} p-4`}>
          <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
            <span>被渠道引用数</span>
            <Network className="h-4 w-4 text-sky-500" />
          </div>
          <div className="mt-2 flex items-baseline gap-2">
            <span className="text-2xl font-bold text-slate-900 dark:text-white">{stats.totalChannels}</span>
            <span className="text-xs text-slate-500 dark:text-slate-400">共享凭证明文与轮换同步</span>
          </div>
        </div>

        <div className={`${CARD} p-4`}>
          <div className="flex items-center justify-between text-xs text-slate-500 dark:text-slate-400">
            <span>覆盖模型总计</span>
            <Layers className="h-4 w-4 text-violet-500" />
          </div>
          <div className="mt-2 flex items-baseline gap-2">
            <span className="text-2xl font-bold text-slate-900 dark:text-white">{stats.uniqueModelCount}</span>
            <span className="text-xs text-slate-500 dark:text-slate-400">关联模型已上线路由</span>
          </div>
        </div>
      </div>

      {banner && (
        <div
          className={`mb-4 flex items-center justify-between rounded-xl border px-4 py-2.5 text-xs ${
            banner.ok
              ? "border-emerald-200 bg-emerald-50 text-emerald-800 dark:border-emerald-500/30 dark:bg-emerald-950/30 dark:text-emerald-200"
              : "border-rose-200 bg-rose-50 text-rose-800 dark:border-rose-500/30 dark:bg-rose-950/30 dark:text-rose-200"
          }`}
        >
          <span>{banner.text}</span>
          <button type="button" onClick={() => setBanner(null)} className="ml-3 opacity-70 hover:opacity-100">
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      )}

      {error && (
        <div className="mb-4 rounded-xl border border-rose-200 bg-rose-50 p-3 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-950/40 dark:text-rose-200">
          {error}
        </div>
      )}

      {/* Search & Vendor Filters */}
      <div className={`${CARD} mb-4 flex flex-wrap items-center justify-between gap-3 p-3`}>
        <input
          type="text"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder="搜索凭证名称、区域、Base URL、关联模型..."
          className="w-full max-w-sm rounded-lg border border-slate-200 bg-slate-50 px-3 py-1.5 text-xs text-slate-900 placeholder:text-slate-400 focus:border-indigo-500 focus:bg-white focus:outline-none dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
        />

        <div className="flex flex-wrap items-center gap-1.5 text-xs">
          <button
            type="button"
            onClick={() => setVendorFilter("all")}
            className={`rounded-lg px-2.5 py-1 font-medium transition-colors ${
              vendorFilter === "all"
                ? "bg-indigo-600 text-white"
                : "border border-slate-200 bg-slate-50 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800/70 dark:text-slate-300"
            }`}
          >
            全部厂商 ({items.length})
          </button>
          {(Object.keys(VENDOR_META) as VendorKey[]).map((key) => {
            const count = items.filter((c) => getVendorMeta(c.vendor, c.provider_type).key === key).length;
            if (count === 0 && vendorFilter !== key) return null;
            return (
              <button
                key={key}
                type="button"
                onClick={() => setVendorFilter(key)}
                className={`rounded-lg px-2.5 py-1 font-medium transition-colors ${
                  vendorFilter === key
                    ? "bg-indigo-600 text-white"
                    : "border border-slate-200 bg-slate-50 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800/70 dark:text-slate-300"
                }`}
              >
                {VENDOR_META[key].shortLabel} ({count})
              </button>
            );
          })}
        </div>
      </div>

      {/* Credential Cards */}
      <div className="space-y-3">
        {!loading && filtered.length === 0 ? (
          <div className={`${CARD} p-10 text-center`}>
            <KeySquare className="mx-auto mb-3 h-9 w-9 text-slate-300 dark:text-slate-600" />
            <p className="text-sm font-medium text-slate-700 dark:text-slate-200">暂无匹配的外部凭证</p>
            <p className="mt-1 text-xs text-slate-500 dark:text-slate-400">
              点击右上角「新建外部凭证」提前录入微软云 / 移动云 / 私有云或商业模型平台的 API Key，随后可在模型管理中一键注册绑定。
            </p>
          </div>
        ) : (
          filtered.map((cred) => {
            const vendorMeta = getVendorMeta(cred.vendor, cred.provider_type);
            const revealedPlain = revealedKeys[cred.id];
            const isRevealed = revealedPlain !== undefined;
            const probe = testResults[cred.id];
            const headerEntries = Object.entries(cred.extra_headers || {});

            return (
              <div key={cred.id} className={`${CARD} p-4 transition-colors`}>
                <div className="flex flex-wrap items-start justify-between gap-4">
                  {/* Left: Identity & Config */}
                  <div className="min-w-0 flex-1 space-y-2.5">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-mono text-xs text-slate-400 dark:text-slate-500">#{cred.id}</span>
                      <h2 className="text-sm font-semibold text-slate-900 dark:text-white">{cred.name}</h2>
                      <span className={`rounded-md border px-2 py-0.5 text-[11px] font-medium ${vendorMeta.badgeClass}`}>
                        {vendorMeta.label}
                      </span>
                      {cred.region && (
                        <span className="rounded bg-slate-100 px-2 py-0.5 text-[11px] text-slate-600 dark:bg-slate-800 dark:text-slate-300">
                          区域: {cred.region}
                        </span>
                      )}
                      <span className="rounded bg-slate-100 px-2 py-0.5 font-mono text-[11px] text-slate-600 dark:bg-slate-800 dark:text-slate-300">
                        {cred.provider_type}
                      </span>
                      <span
                        className={`rounded-full px-2 py-0.5 text-[11px] font-medium ${
                          cred.status === 1
                            ? "bg-emerald-50 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300"
                            : "bg-slate-100 text-slate-500 dark:bg-slate-800 dark:text-slate-400"
                        }`}
                      >
                        {cred.status === 1 ? "启用中" : "已停用"}
                      </span>
                    </div>

                    <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-slate-600 dark:text-slate-300">
                      <span className="font-mono">Endpoint: {cred.base_url}</span>
                      {cred.api_version && <span className="font-mono text-slate-500">api-version: {cred.api_version}</span>}
                      {cred.remark && <span className="text-slate-500 dark:text-slate-400">备注: {cred.remark}</span>}
                    </div>

                    {/* Secret Key Reveal / Copy Row */}
                    <div className="flex flex-wrap items-center gap-2 rounded-lg border border-slate-200 bg-slate-50/90 px-3 py-2 text-xs dark:border-slate-800 dark:bg-[#090d16]">
                      <span className="font-medium text-slate-500 dark:text-slate-400">外部 API Key：</span>
                      <code className="font-mono text-slate-800 dark:text-slate-100">
                        {isRevealed ? revealedPlain || "(空)" : cred.key_masked || "未设置"}
                      </code>
                      <button
                        type="button"
                        onClick={() => void handleToggleReveal(cred.id)}
                        disabled={revealingId === cred.id}
                        className="inline-flex items-center gap-1 rounded border border-slate-200 bg-white px-2 py-0.5 text-[11px] text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200"
                      >
                        {isRevealed ? <EyeOff className="h-3 w-3" /> : <Eye className="h-3 w-3" />}
                        {revealingId === cred.id ? "解密中..." : isRevealed ? "隐藏" : "查看"}
                      </button>
                      <button
                        type="button"
                        onClick={() => void handleCopyCredentialKey(cred.id)}
                        className="inline-flex items-center gap-1 rounded border border-slate-200 bg-white px-2 py-0.5 text-[11px] text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200"
                      >
                        {copiedId === cred.id ? <Check className="h-3 w-3 text-emerald-500" /> : <Copy className="h-3 w-3" />}
                        {copiedId === cred.id ? "已复制" : "复制 Key"}
                      </button>
                    </div>

                    {/* Extra Headers + Channel & Model Bindings */}
                    <div className="flex flex-wrap items-center gap-2 text-[11px]">
                      <span className="rounded-md border border-indigo-200 bg-indigo-50 px-2 py-0.5 font-medium text-indigo-700 dark:border-indigo-500/30 dark:bg-indigo-500/15 dark:text-indigo-300">
                        引用渠道: {cred.channel_count} 个
                      </span>
                      {headerEntries.map(([hk, hv]) => (
                        <span
                          key={hk}
                          className="rounded-md border border-slate-200 bg-slate-100 px-2 py-0.5 font-mono text-slate-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300"
                        >
                          Header {hk}: {hv}
                        </span>
                      ))}
                      {(cred.bound_models || []).length > 0 ? (
                        (cred.bound_models || []).map((m) => (
                          <span
                            key={m}
                            className="rounded-md border border-emerald-200 bg-emerald-50 px-2 py-0.5 font-mono text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-500/15 dark:text-emerald-300"
                          >
                            {m}
                          </span>
                        ))
                      ) : (
                        <span className="text-slate-400 dark:text-slate-500">
                          暂未关联模型 ·{" "}
                          <Link href="/models" className="text-indigo-600 underline hover:text-indigo-500 dark:text-indigo-400">
                            去模型管理一键绑定
                          </Link>
                        </span>
                      )}
                    </div>

                    {/* Inline Test Probe Result */}
                    {probe && (
                      <div
                        className={`rounded-lg border px-3 py-1.5 text-xs ${
                          probe.success
                            ? "border-emerald-200 bg-emerald-50/70 text-emerald-800 dark:border-emerald-500/30 dark:bg-emerald-950/30 dark:text-emerald-200"
                            : "border-rose-200 bg-rose-50/70 text-rose-800 dark:border-rose-500/30 dark:bg-rose-950/30 dark:text-rose-200"
                        }`}
                      >
                        <span className="font-semibold">{probe.success ? "连通性通过" : "探测异常"}</span> · HTTP {probe.status_code} ·{" "}
                        {probe.latency_ms} ms · {probe.message}
                      </div>
                    )}
                  </div>

                  {/* Right: Actions */}
                  <div className="flex shrink-0 flex-wrap items-center gap-1.5 text-xs">
                    <button
                      type="button"
                      onClick={() => void handleTestCredential(cred)}
                      disabled={testingId === cred.id}
                      className="flex items-center gap-1 rounded-lg border border-sky-200 bg-sky-50 px-2.5 py-1.5 font-medium text-sky-700 hover:bg-sky-100 disabled:opacity-60 dark:border-sky-500/30 dark:bg-sky-500/15 dark:text-sky-300"
                    >
                      <Activity className={`h-3.5 w-3.5 ${testingId === cred.id ? "animate-pulse" : ""}`} />
                      {testingId === cred.id ? "探测中..." : "测活"}
                    </button>
                    <button
                      type="button"
                      onClick={() => void handleFetchCredentialModels(cred)}
                      disabled={probingModelsId === cred.id}
                      title="使用此凭证探测上游开放的模型清单"
                      className="flex items-center gap-1 rounded-lg border border-indigo-200 bg-indigo-50 px-2.5 py-1.5 font-medium text-indigo-700 hover:bg-indigo-100 disabled:opacity-60 dark:border-indigo-500/30 dark:bg-indigo-500/15 dark:text-indigo-300"
                    >
                      <DownloadCloud className={`h-3.5 w-3.5 ${probingModelsId === cred.id ? "animate-bounce" : ""}`} />
                      {probingModelsId === cred.id ? "拉取中..." : "探测模型"}
                    </button>
                    <button
                      type="button"
                      onClick={() => openEditModal(cred)}
                      className="flex items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 py-1.5 text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200"
                    >
                      <Pencil className="h-3.5 w-3.5" />
                      编辑
                    </button>
                    <button
                      type="button"
                      onClick={() => void handleToggleStatus(cred)}
                      className="rounded-lg border border-slate-200 bg-white px-2.5 py-1.5 text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200"
                    >
                      {cred.status === 1 ? "停用" : "启用"}
                    </button>
                    <button
                      type="button"
                      onClick={() => void handleDelete(cred)}
                      title={cred.channel_count > 0 ? `当前被 ${cred.channel_count} 个渠道引用，需先解绑` : "删除凭证"}
                      className="flex items-center gap-1 rounded-lg border border-rose-200 bg-rose-50 px-2.5 py-1.5 text-rose-700 hover:bg-rose-100 dark:border-rose-500/30 dark:bg-rose-500/15 dark:text-rose-300"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                      删除
                    </button>
                  </div>
                </div>
              </div>
            );
          })
        )}
      </div>

      {/* Add / Edit External Credential Modal */}
      {modalOpen && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 p-4 backdrop-blur-xs dark:bg-black/70">
          <div className="max-h-[92vh] w-full max-w-2xl overflow-y-auto rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-700 dark:bg-[#0f1624]">
            <div className="mb-4 flex items-center justify-between">
              <div>
                <h2 className="text-base font-semibold text-slate-900 dark:text-white">
                  {form.id ? `编辑外部凭证 #${form.id}` : "新建外部云厂商凭证"}
                </h2>
                <p className="mt-0.5 text-xs text-slate-500 dark:text-slate-400">
                  凭证中的外部 Key 以 AES-256-GCM 加密存储，编辑保存后自动下发同步到所有引用该凭证的上游渠道。
                </p>
              </div>
              <button type="button" onClick={() => setModalOpen(false)} className="text-slate-400 hover:text-slate-700 dark:hover:text-white">
                <X className="h-5 w-5" />
              </button>
            </div>

            {/* Quick Cloud Vendor Presets */}
            <div className="mb-4 rounded-xl border border-slate-200 bg-slate-50 p-3 dark:border-slate-800 dark:bg-[#090d16]">
              <div className="mb-2 flex items-center justify-between">
                <span className="text-[11px] font-medium text-slate-600 dark:text-slate-300">云厂商快速填充模板：</span>
                <button
                  type="button"
                  onClick={() => setForm((p) => ({ ...p, base_url: LOCAL_MOCK_URL }))}
                  className="text-[11px] font-medium text-indigo-600 hover:underline dark:text-indigo-400"
                >
                  填充本地 Mock 压测地址 ({LOCAL_MOCK_URL})
                </button>
              </div>
              <div className="flex flex-wrap gap-1.5">
                {VENDOR_PRESETS.map((preset) => (
                  <button
                    key={preset.id}
                    type="button"
                    onClick={() => applyPreset(preset.id)}
                    className={`rounded-lg border px-2.5 py-1 text-[11px] font-medium transition-colors ${
                      form.vendor === preset.vendor
                        ? "border-indigo-500 bg-indigo-50 text-indigo-700 dark:bg-indigo-500/20 dark:text-indigo-200"
                        : "border-slate-200 bg-white text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300"
                    }`}
                  >
                    {preset.title}
                  </button>
                ))}
              </div>
            </div>

            {modalError && (
              <div className="mb-3 rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700 dark:border-rose-500/30 dark:bg-rose-950/40 dark:text-rose-200">
                {modalError}
              </div>
            )}

            <form onSubmit={handleSubmit} className="space-y-3 text-xs">
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">凭证名称 *</label>
                  <input
                    required
                    value={form.name}
                    onChange={(e) => setForm({ ...form, name: e.target.value })}
                    placeholder="如：微软云东亚主账号、移动云 MaaS 密钥"
                    className={INPUT}
                  />
                </div>
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">所属云厂商</label>
                  <select value={form.vendor} onChange={(e) => setForm({ ...form, vendor: e.target.value })} className={INPUT}>
                    {(Object.keys(VENDOR_META) as VendorKey[]).map((k) => (
                      <option key={k} value={k}>
                        {VENDOR_META[k].label} ({k})
                      </option>
                    ))}
                  </select>
                </div>
              </div>

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">接入协议</label>
                  <select
                    value={form.provider_type}
                    onChange={(e) => setForm({ ...form, provider_type: e.target.value })}
                    className={INPUT}
                  >
                    <option value="openai">OpenAI / 兼容协议</option>
                    <option value="azure_openai">微软云 Azure OpenAI</option>
                    <option value="anthropic">Anthropic Claude</option>
                    <option value="mock">本地 Mock 桩点</option>
                  </select>
                </div>
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">区域 / 算力池</label>
                  <input
                    value={form.region}
                    onChange={(e) => setForm({ ...form, region: e.target.value })}
                    placeholder="如：eastasia / 呼和浩特池"
                    className={INPUT}
                  />
                </div>
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">API Version</label>
                  <input
                    value={form.api_version}
                    onChange={(e) => setForm({ ...form, api_version: e.target.value })}
                    placeholder={form.provider_type === "azure_openai" ? "2024-10-21" : "可选（Azure 必填）"}
                    className={INPUT}
                  />
                </div>
              </div>

              <div>
                <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">上游 Endpoint (Base URL) *</label>
                <input
                  required
                  value={form.base_url}
                  onChange={(e) => setForm({ ...form, base_url: e.target.value })}
                  placeholder="https://api.openai.com 或 https://xxx.openai.azure.com"
                  className={`${INPUT} font-mono`}
                />
              </div>

              <div>
                <div className="mb-1 flex items-center justify-between">
                  <label className="font-medium text-slate-700 dark:text-slate-300">
                    外部厂商 API Key {form.id ? "（留空则保持原加密密钥不变）" : "*"}
                  </label>
                  {form.id && (
                    <button
                      type="button"
                      onClick={async () => {
                        try {
                          const res = await revealCredential(form.id!);
                          setForm((prev) => ({ ...prev, api_key: res.api_key }));
                          setShowModalKey(true);
                        } catch (err) {
                          setModalError(err instanceof Error ? err.message : String(err));
                        }
                      }}
                      className="text-[11px] font-medium text-indigo-600 hover:underline dark:text-indigo-400"
                    >
                      载入当前明文 Key 便于修改
                    </button>
                  )}
                </div>
                <div className="flex items-center gap-1.5">
                  <input
                    type={showModalKey ? "text" : "password"}
                    value={form.api_key}
                    onChange={(e) => setForm({ ...form, api_key: e.target.value })}
                    placeholder={form.id ? "输入新外部 API Key 以完成轮换..." : "输入 sk-... / Azure api-key / 移动云 AK"}
                    className={`${INPUT} font-mono`}
                  />
                  <button
                    type="button"
                    onClick={() => setShowModalKey((v) => !v)}
                    title={showModalKey ? "隐藏" : "显示"}
                    className="rounded-lg border border-slate-200 bg-slate-50 p-2 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300"
                  >
                    {showModalKey ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
                  </button>
                  <button
                    type="button"
                    disabled={!form.api_key}
                    onClick={async () => {
                      const ok = await copyToClipboard(form.api_key);
                      if (ok) {
                        setModalCopied(true);
                        setTimeout(() => setModalCopied(false), 1800);
                      }
                    }}
                    title="复制输入框密钥"
                    className="rounded-lg border border-slate-200 bg-slate-50 p-2 text-slate-600 hover:bg-slate-100 disabled:opacity-40 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300"
                  >
                    {modalCopied ? <Check className="h-4 w-4 text-emerald-500" /> : <Copy className="h-4 w-4" />}
                  </button>
                </div>
              </div>

              {/* Extra Headers KV Editor */}
              <div className="rounded-xl border border-slate-200 bg-slate-50/70 p-3 dark:border-slate-800 dark:bg-[#090d16]">
                <div className="mb-2 flex items-center justify-between">
                  <div>
                    <span className="font-medium text-slate-700 dark:text-slate-200">自定义上游请求头（Extra Headers）</span>
                    <p className="text-[11px] text-slate-500 dark:text-slate-400">
                      如移动云租户头 <code className="font-mono">X-Tenant-Code</code>、OpenAI <code className="font-mono">OpenAI-Organization</code>（Host / Content-Length 自动忽略）
                    </p>
                  </div>
                  <button
                    type="button"
                    onClick={() => setForm((p) => ({ ...p, extra_headers: [...p.extra_headers, { key: "", value: "" }] }))}
                    className="inline-flex items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 py-1 text-[11px] font-medium text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-200"
                  >
                    <Plus className="h-3 w-3" />
                    添加请求头
                  </button>
                </div>

                {form.extra_headers.length === 0 ? (
                  <p className="text-[11px] text-slate-400 dark:text-slate-500">当前无额外请求头，按标准厂商认证头下发。</p>
                ) : (
                  <div className="space-y-2">
                    {form.extra_headers.map((pair, idx) => (
                      <div key={idx} className="grid grid-cols-[1fr_1.4fr_auto] gap-2">
                        <input
                          value={pair.key}
                          onChange={(e) => {
                            const next = [...form.extra_headers];
                            next[idx] = { ...next[idx], key: e.target.value };
                            setForm({ ...form, extra_headers: next });
                          }}
                          placeholder="Header 名称，如 OpenAI-Organization"
                          className={`${INPUT} font-mono`}
                        />
                        <input
                          value={pair.value}
                          onChange={(e) => {
                            const next = [...form.extra_headers];
                            next[idx] = { ...next[idx], value: e.target.value };
                            setForm({ ...form, extra_headers: next });
                          }}
                          placeholder="Header 值"
                          className={`${INPUT} font-mono`}
                        />
                        <button
                          type="button"
                          onClick={() =>
                            setForm((p) => ({ ...p, extra_headers: p.extra_headers.filter((_, i) => i !== idx) }))
                          }
                          className="rounded-lg border border-rose-200 bg-rose-50 px-2 text-rose-600 hover:bg-rose-100 dark:border-rose-500/30 dark:bg-rose-500/15 dark:text-rose-300"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    ))}
                  </div>
                )}
              </div>

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">备注说明</label>
                  <input
                    value={form.remark}
                    onChange={(e) => setForm({ ...form, remark: e.target.value })}
                    placeholder="如：归属 AI 平台组 / 月结企业账号"
                    className={INPUT}
                  />
                </div>
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">凭证状态</label>
                  <select
                    value={form.status}
                    onChange={(e) => setForm({ ...form, status: Number(e.target.value) })}
                    className={INPUT}
                  >
                    <option value={1}>启用（允许渠道关联与放行）</option>
                    <option value={2}>停用（暂停下发）</option>
                  </select>
                </div>
              </div>

              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setModalOpen(false)}
                  className="rounded-lg border border-slate-200 px-4 py-2 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                >
                  取消
                </button>
                <button
                  type="submit"
                  disabled={saving}
                  className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500 disabled:opacity-60"
                >
                  {saving ? "保存中..." : form.id ? "保存并同步关联渠道" : "创建外部凭证"}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
      {/* Credential Available Models Discovery Modal */}
      {modelsModal && (() => {
        const addedSet = new Set((modelsModal.added_models || []).map((m) => m.toLowerCase()));
        const boundSet = new Set((modelsModal.existing_models || []).map((m) => m.toLowerCase()));
        const unpricedSet = new Set((modelsModal.unpriced_models || []).map((m) => m.toLowerCase()));
        const q = modelsQuery.trim().toLowerCase();
        const visible = modelsModal.models.filter((m) => {
          const lk = m.toLowerCase();
          if (q && !lk.includes(q)) return false;
          if (modelsFilter === "added") return addedSet.has(lk);
          if (modelsFilter === "bound") return boundSet.has(lk);
          if (modelsFilter === "unpriced") return unpricedSet.has(lk);
          return true;
        });

        return (
          <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 p-4 backdrop-blur-xs dark:bg-black/70">
            <div className="max-h-[90vh] w-full max-w-2xl overflow-y-auto rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-700 dark:bg-[#0f1624]">
              <div className="mb-3 flex items-start justify-between gap-3">
                <div>
                  <h2 className="text-base font-semibold text-slate-900 dark:text-white">
                    凭证可用模型探测 · #{modelsModal.credential_id} {modelsModal.credential_name}
                  </h2>
                  <p className="mt-0.5 text-xs text-slate-600 dark:text-slate-400">{modelsModal.message}</p>
                  {modelsModal.probe_target && (
                    <div className="mt-0.5 truncate font-mono text-[10px] text-slate-400" title={modelsModal.probe_target}>
                      探测地址: {modelsModal.probe_target}
                    </div>
                  )}
                </div>
                <button
                  type="button"
                  onClick={() => setModelsModal(null)}
                  className="text-slate-400 hover:text-slate-700 dark:hover:text-white"
                >
                  <X className="h-5 w-5" />
                </button>
              </div>

              {modelsModal.warning && (
                <div className="mb-3 flex items-start gap-2 rounded-xl border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-800 dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-200">
                  <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />
                  <span>{modelsModal.warning}</span>
                </div>
              )}

              <div className="mb-3 flex flex-wrap items-center gap-2 text-xs">
                <div className="relative min-w-[180px] flex-1">
                  <Search className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-slate-400" />
                  <input
                    value={modelsQuery}
                    onChange={(e) => setModelsQuery(e.target.value)}
                    placeholder="搜索上游模型 ID..."
                    className="w-full rounded-lg border border-slate-200 bg-slate-50 py-1.5 pl-8 pr-3 text-xs text-slate-800 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                  />
                </div>
                <div className="inline-flex rounded-lg border border-slate-200 bg-slate-50 p-0.5 text-[11px] dark:border-slate-700 dark:bg-[#090d16]">
                  {(
                    [
                      { k: "all", label: `全部(${modelsModal.models.length})` },
                      { k: "added", label: `未绑定(${(modelsModal.added_models || []).length})` },
                      { k: "bound", label: `已绑定(${(modelsModal.existing_models || []).length})` },
                      { k: "unpriced", label: `未定价(${(modelsModal.unpriced_models || []).length})` },
                    ] as const
                  ).map((tab) => (
                    <button
                      key={tab.k}
                      type="button"
                      onClick={() => setModelsFilter(tab.k)}
                      className={`rounded px-2 py-0.5 font-medium ${
                        modelsFilter === tab.k
                          ? "bg-indigo-600 text-white"
                          : "text-slate-600 hover:text-slate-900 dark:text-slate-400"
                      }`}
                    >
                      {tab.label}
                    </button>
                  ))}
                </div>
              </div>

              <div className="max-h-72 overflow-y-auto rounded-xl border border-slate-200 bg-slate-50 p-3 dark:border-slate-800 dark:bg-[#090d16]">
                {visible.length === 0 ? (
                  <div className="py-6 text-center text-xs text-slate-400">当前筛选下无匹配模型</div>
                ) : (
                  <div className="flex flex-wrap gap-1.5">
                    {visible.map((m) => {
                      const lk = m.toLowerCase();
                      const isAdded = addedSet.has(lk);
                      const isUnpriced = unpricedSet.has(lk);
                      return (
                        <button
                          key={m}
                          type="button"
                          onClick={async () => {
                            const ok = await copyToClipboard(m);
                            if (ok) {
                              setBanner({ ok: true, text: `已复制模型标识「${m}」` });
                            }
                          }}
                          title="点击复制模型 ID"
                          className={`inline-flex items-center gap-1.5 rounded-lg border px-2.5 py-1 font-mono text-[11px] transition hover:border-indigo-400 ${
                            isAdded
                              ? "border-emerald-200 bg-emerald-50 text-emerald-800 dark:border-emerald-500/30 dark:bg-emerald-500/15 dark:text-emerald-200"
                              : "border-slate-200 bg-white text-slate-700 dark:border-slate-700 dark:bg-[#0f1624] dark:text-slate-200"
                          }`}
                        >
                          <span>{m}</span>
                          {isAdded ? (
                            <span className="rounded bg-emerald-600/15 px-1 text-[9px] font-semibold text-emerald-700 dark:text-emerald-300">
                              待绑定
                            </span>
                          ) : (
                            <span className="rounded bg-slate-200/80 px-1 text-[9px] text-slate-600 dark:bg-slate-800 dark:text-slate-400">
                              已绑定
                            </span>
                          )}
                          {isUnpriced && (
                            <span className="rounded bg-amber-500/15 px-1 text-[9px] text-amber-700 dark:text-amber-300">
                              未定价
                            </span>
                          )}
                        </button>
                      );
                    })}
                  </div>
                )}
              </div>

              <div className="mt-4 flex flex-wrap items-center justify-between gap-2 text-xs">
                {(modelsModal.unpriced_models || []).length > 0 ? (
                  <button
                    type="button"
                    disabled={creatingPricings}
                    onClick={() => void handleEnsureUnpricedFromModal()}
                    className="inline-flex items-center gap-1 rounded-lg bg-amber-600 px-3 py-1.5 text-[11px] font-semibold text-white hover:bg-amber-500 disabled:opacity-50"
                  >
                    <Sparkles className="h-3.5 w-3.5" />
                    {creatingPricings
                      ? "补录中..."
                      : `一键补录 ${(modelsModal.unpriced_models || []).length} 个未定价模型默认计费`}
                  </button>
                ) : (
                  <span className="text-[11px] text-emerald-600 dark:text-emerald-400">
                    探测到的模型均已存在计费单价
                  </span>
                )}
                <div className="flex items-center gap-2">
                  <Link
                    href={`/channels?new_channel_cred=${modelsModal.credential_id}`}
                    className="inline-flex items-center gap-1 rounded-lg bg-indigo-600 px-3.5 py-2 font-semibold text-white hover:bg-indigo-500"
                  >
                    用此凭证新建渠道
                    <ExternalLink className="h-3.5 w-3.5" />
                  </Link>
                  <button
                    type="button"
                    onClick={() => setModelsModal(null)}
                    className="rounded-lg border border-slate-200 px-4 py-2 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                  >
                    关闭
                  </button>
                </div>
              </div>
            </div>
          </div>
        );
      })()}
    </AppShell>
  );
}
