"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import Link from "next/link";
import {
  Activity,
  AlertTriangle,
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
  Search,
  Sparkles,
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
  ensureDefaultPricings,
  fetchChannelModels,
  listChannelRuntimeStats,
  listChannels,
  listCredentials,
  listModelPricings,
  previewChannelModels,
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
  manualModelInput: string;
  saveAsDraft: boolean;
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
  manualModelInput: "",
  saveAsDraft: false,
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

function parseModelListText(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(/[,，\n]/)) {
    const t = part.trim();
    if (!t || seen.has(t)) continue;
    seen.add(t);
    out.push(t);
  }
  return out;
}

function suggestStandardModelAlias(upstreamModel: string): string {
  const raw = upstreamModel.trim();
  const tail = raw.includes("/") ? raw.slice(raw.lastIndexOf("/") + 1) : raw;
  const cleaned = tail
    .replace(/-(awq|gptq|fp8|bf16|fp16|int8|int4|prod|deploy)$/i, "")
    .trim()
    .toLowerCase();
  return cleaned || raw.toLowerCase();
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
  const [discoverQuery, setDiscoverQuery] = useState("");
  const [discoverFilter, setDiscoverFilter] = useState<"all" | "added" | "existing" | "removed" | "unpriced">("all");
  const [discoverMode, setDiscoverMode] = useState<"merge" | "replace">("merge");
  const [discoverSelected, setDiscoverSelected] = useState<string[]>([]);
  const [discoverMappingDrafts, setDiscoverMappingDrafts] = useState<Record<string, string>>({});
  const [discoverAliasFor, setDiscoverAliasFor] = useState<string | null>(null);
  const [discoverAliasInput, setDiscoverAliasInput] = useState("");
  const [discoverAutoCreatePricings, setDiscoverAutoCreatePricings] = useState(true);

  const [previewResult, setPreviewResult] = useState<ChannelModelsDiscoverResult | null>(null);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState("");
  const [previewQuery, setPreviewQuery] = useState("");
  const [previewFilter, setPreviewFilter] = useState<"all" | "added" | "selected" | "unpriced">("all");
  const [previewChecked, setPreviewChecked] = useState<string[]>([]);

  const [unpricedNoticeModels, setUnpricedNoticeModels] = useState<string[]>([]);
  const [creatingPricings, setCreatingPricings] = useState(false);
  const handledCredQueryRef = useRef(false);

  const [copiedChannelId, setCopiedChannelId] = useState<number | null>(null);
  const [copyNotice, setCopyNotice] = useState("");
  const [modalShowKey, setModalShowKey] = useState(false);
  const [modalKeyCopied, setModalKeyCopied] = useState(false);
  const [modalKeyLoading, setModalKeyLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  const pricedLowerSet = useMemo(() => {
    const s = new Set<string>();
    for (const p of pricings) {
      const m = p.model.trim().toLowerCase();
      if (m) s.add(m);
    }
    return s;
  }, [pricings]);

  const modalModels = useMemo(() => parseModelListText(modal.modelsText), [modal.modelsText]);

  const modalUnpricedModels = useMemo(
    () => modalModels.filter((m) => !pricedLowerSet.has(m.toLowerCase())),
    [modalModels, pricedLowerSet],
  );

  const resetModalPreview = useCallback(() => {
    setPreviewResult(null);
    setPreviewError("");
    setPreviewQuery("");
    setPreviewFilter("all");
    setPreviewChecked([]);
  }, []);

  const closeChannelModal = useCallback(() => {
    setModal(EMPTY_MODAL);
    setModalShowKey(false);
    resetModalPreview();
  }, [resetModalPreview]);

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

  // Support deep link from /credentials ("用此凭证新建渠道") via ?new_channel_cred=<id>.
  useEffect(() => {
    if (handledCredQueryRef.current || credentials.length === 0 || typeof window === "undefined") return;
    const params = new URLSearchParams(window.location.search);
    const rawCredId = params.get("new_channel_cred");
    if (!rawCredId) return;
    const credId = Number(rawCredId);
    const cred = credentials.find((c) => c.id === credId);
    handledCredQueryRef.current = true;
    if (!cred) return;
    setModalShowKey(false);
    setModalKeyCopied(false);
    resetModalPreview();
    setModal({
      ...EMPTY_MODAL,
      open: true,
      keySource: "credential",
      credentialId: cred.id,
      name: `${cred.name}-渠道`,
      vendor: normalizeVendorKey(cred.vendor, cred.provider_type),
      provider_type: cred.provider_type,
      region: cred.region || "",
      api_version: cred.api_version || "",
      base_url: cred.base_url,
      modelsText: "",
    });
    params.delete("new_channel_cred");
    const nextUrl = `${window.location.pathname}${params.toString() ? `?${params.toString()}` : ""}`;
    window.history.replaceState({}, "", nextUrl);
  }, [credentials, resetModalPreview]);

  const applyCredentialSelection = (credId: number) => {
    const cred = credentials.find((c) => c.id === credId);
    resetModalPreview();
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
    resetModalPreview();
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

  const addManualModelsToForm = () => {
    const incoming = parseModelListText(modal.manualModelInput);
    if (incoming.length === 0) return;
    const merged = Array.from(new Set([...parseModelListText(modal.modelsText), ...incoming]));
    setModal((prev) => ({
      ...prev,
      modelsText: merged.join(", "),
      manualModelInput: "",
    }));
  };

  const removeModelFromForm = (target: string) => {
    const next = parseModelListText(modal.modelsText).filter((m) => m !== target);
    setModal((prev) => ({ ...prev, modelsText: next.join(", ") }));
  };

  const handleModalPreviewModels = async () => {
    setPreviewLoading(true);
    setPreviewError("");
    try {
      if (modal.keySource === "credential" && !modal.credentialId) {
        setPreviewError("请先选择一条外部凭证，或切换到「渠道独立内联密钥」并填写 Base URL");
        setPreviewLoading(false);
        return;
      }
      if (!modal.base_url.trim()) {
        setPreviewError("请先填写接口地址 (Base URL) 再拉取上游模型");
        setPreviewLoading(false);
        return;
      }
      const res = await previewChannelModels({
        ...(modal.editingId ? { channel_id: modal.editingId } : {}),
        ...(modal.keySource === "credential" ? { credential_id: modal.credentialId } : {}),
        vendor: modal.vendor,
        provider_type: modal.provider_type,
        base_url: modal.base_url.trim(),
        api_version: modal.api_version.trim(),
        ...(modal.keySource === "inline" && modal.api_key.trim() ? { api_key: modal.api_key.trim() } : {}),
        current_models: parseModelListText(modal.modelsText),
        model_mapping: rowsToMapRecord(modal.mappingRows),
      });
      setPreviewResult(res);
      setPreviewQuery("");
      setPreviewFilter("all");
      const defaultChecked =
        (res.added_models && res.added_models.length > 0 ? res.added_models : res.models) || [];
      setPreviewChecked(defaultChecked);
    } catch (err) {
      setPreviewError(err instanceof Error ? err.message : "从上游拉取模型失败");
    } finally {
      setPreviewLoading(false);
    }
  };

  const applyPreviewSelection = (mode: "merge" | "replace") => {
    if (previewChecked.length === 0) return;
    const current = parseModelListText(modal.modelsText);
    const next = mode === "replace" ? Array.from(new Set(previewChecked)) : Array.from(new Set([...current, ...previewChecked]));
    setModal((prev) => ({ ...prev, modelsText: next.join(", ") }));
    setCopyNotice(
      mode === "replace"
        ? `已将勾选的 ${next.length} 个模型替换填入表单`
        : `已将勾选的 ${previewChecked.length} 个模型合并填入表单（当前共 ${next.length} 个）`,
    );
    setTimeout(() => setCopyNotice(""), 2600);
  };

  const addQuickMappingFromPreview = (upstreamModel: string) => {
    const alias = suggestStandardModelAlias(upstreamModel);
    setModal((prev) => {
      const currentModels = parseModelListText(prev.modelsText);
      const nextModels = currentModels.includes(alias) ? currentModels : [...currentModels, alias];
      const existingIdx = prev.mappingRows.findIndex(
        (r) => r.from.trim().toLowerCase() === alias.toLowerCase() || r.to.trim() === upstreamModel,
      );
      const nextRows = [...prev.mappingRows];
      if (existingIdx >= 0) {
        nextRows[existingIdx] = { from: alias, to: upstreamModel };
      } else {
        nextRows.push({ from: alias, to: upstreamModel });
      }
      return {
        ...prev,
        modelsText: nextModels.join(", "),
        mappingRows: nextRows,
      };
    });
    setCopyNotice(`已添加映射 ${alias} → ${upstreamModel} 并加入对外模型列表`);
    setTimeout(() => setCopyNotice(""), 2600);
  };

  const handleEnsureDefaultPricings = async (models: string[], alsoRefreshDiscover = false) => {
    if (models.length === 0) return;
    setCreatingPricings(true);
    setError("");
    try {
      const res = await ensureDefaultPricings(models);
      setCopyNotice(res.message);
      setUnpricedNoticeModels([]);
      if (alsoRefreshDiscover && discoverModal) {
        setDiscoverModal((prev) =>
          prev
            ? {
                ...prev,
                unpriced_models: (prev.unpriced_models || []).filter(
                  (m) => !models.some((c) => c.toLowerCase() === m.toLowerCase()),
                ),
              }
            : null,
        );
      }
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "补录默认计费失败");
    } finally {
      setCreatingPricings(false);
    }
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    setError("");
    try {
      const models = parseModelListText(modal.modelsText);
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

      if (!modal.saveAsDraft && models.length === 0) {
        setError("启用中的渠道至少需要配置一个模型：请点击「从上游拉取模型」勾选、手动添加，或勾选「保存为停用草稿」");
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
          ...(modal.saveAsDraft ? { status: 2 } : {}),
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
          ...(modal.saveAsDraft ? { status: 2 } : {}),
        });
      }
      const unpricedAfterSave = models.filter((m) => !pricedLowerSet.has(m.toLowerCase()));
      setUnpricedNoticeModels(unpricedAfterSave);
      setCopyNotice(
        modal.saveAsDraft
          ? `渠道「${modal.name}」已保存为停用草稿，后续可在列表点击「同步模型」拉取并启用`
          : `渠道「${modal.name}」已保存并热更新路由（共 ${models.length} 个模型）`,
      );
      closeChannelModal();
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
      const res = await fetchChannelModels(ch.id, { apply: false });
      setDiscoverModal(res);
      setDiscoverQuery("");
      setDiscoverFilter("all");
      setDiscoverMode("merge");
      setDiscoverSelected(res.added_models || []);
      setDiscoverMappingDrafts({});
      setDiscoverAliasFor(null);
      setDiscoverAliasInput("");
      setDiscoverAutoCreatePricings(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : `拉取渠道 #${ch.id} 模型列表失败`);
    } finally {
      setDiscoverLoadingId(null);
    }
  };

  const switchDiscoverMode = (nextMode: "merge" | "replace") => {
    setDiscoverMode(nextMode);
    if (!discoverModal) return;
    if (nextMode === "merge") {
      setDiscoverSelected(discoverModal.added_models || []);
    } else {
      const removedSet = new Set((discoverModal.removed_models || []).map((m) => m.toLowerCase()));
      const keptExisting = (discoverModal.existing_models || []).filter((m) => !removedSet.has(m.toLowerCase()));
      const merged = Array.from(new Set([...keptExisting, ...(discoverModal.added_models || [])]));
      setDiscoverSelected(merged);
    }
  };

  const handleApplyDiscover = async () => {
    if (!discoverModal) return;
    setSaving(true);
    setError("");
    try {
      const mappingAdditions: Record<string, string> = {};
      const mappedUpstreams = new Set<string>();
      for (const [upModel, stdAlias] of Object.entries(discoverMappingDrafts)) {
        const alias = stdAlias.trim();
        if (alias && alias !== upModel) {
          mappingAdditions[alias] = upModel;
          mappedUpstreams.add(upModel);
        }
      }
      // If user configured an alias for an upstream model, route via the alias instead of adding the raw upstream ID twice.
      const finalSelected = discoverSelected.filter((m) => !mappedUpstreams.has(m));
      for (const alias of Object.keys(mappingAdditions)) {
        if (!finalSelected.includes(alias)) {
          finalSelected.push(alias);
        }
      }

      if (discoverMode === "replace" && finalSelected.length === 0) {
        setError("覆盖同步模式至少需要勾选一个模型");
        setSaving(false);
        return;
      }

      const res = await fetchChannelModels(discoverModal.channel_id, {
        apply: true,
        mode: discoverMode,
        selected_models: finalSelected,
        ...(Object.keys(mappingAdditions).length > 0 ? { model_mapping_additions: mappingAdditions } : {}),
        auto_create_pricings: discoverAutoCreatePricings,
      });
      setDiscoverModal(res);
      setDiscoverMappingDrafts({});
      setDiscoverAliasFor(null);
      if (res.unpriced_models && res.unpriced_models.length > 0) {
        setUnpricedNoticeModels(res.unpriced_models);
      }
      setCopyNotice(res.message);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "同步模型失败");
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
                  resetModalPreview();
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
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-emerald-200 bg-emerald-50 px-4 py-2.5 text-xs text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-500/10 dark:text-emerald-300">
            <span>{copyNotice}</span>
            <button type="button" onClick={() => setCopyNotice("")} className="text-[11px] opacity-75 hover:opacity-100">
              关闭
            </button>
          </div>
        )}
        {unpricedNoticeModels.length > 0 && (
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-amber-200 bg-amber-50 px-4 py-2.5 text-xs text-amber-800 dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-200">
            <div className="flex flex-wrap items-center gap-2">
              <AlertTriangle className="h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />
              <span>
                有 <strong>{unpricedNoticeModels.length}</strong> 个同步/保存的模型尚未配置计费单价（当前将走默认兜底费率）：
                <code className="ml-1 font-mono text-[11px]">
                  {unpricedNoticeModels.slice(0, 5).join(", ")}
                  {unpricedNoticeModels.length > 5 ? ` 等 ${unpricedNoticeModels.length} 个` : ""}
                </code>
              </span>
            </div>
            <div className="flex items-center gap-2">
              <button
                type="button"
                disabled={creatingPricings}
                onClick={() => void handleEnsureDefaultPricings(unpricedNoticeModels)}
                className="inline-flex items-center gap-1 rounded-lg bg-amber-600 px-3 py-1.5 text-[11px] font-semibold text-white hover:bg-amber-500 disabled:opacity-50"
              >
                <Sparkles className="h-3.5 w-3.5" />
                {creatingPricings ? "补录中..." : "一键补录默认计费"}
              </button>
              <button
                type="button"
                onClick={() => setUnpricedNoticeModels([])}
                className="text-[11px] text-amber-700 hover:underline dark:text-amber-300"
              >
                忽略
              </button>
            </div>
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
                              {(ch.models || []).length === 0 ? (
                                <span className="inline-flex items-center gap-1 rounded border border-dashed border-amber-300 bg-amber-50 px-2 py-0.5 text-[11px] text-amber-700 dark:border-amber-500/40 dark:bg-amber-500/10 dark:text-amber-300">
                                  草稿 · 暂未绑定模型（点击右侧「同步模型」拉取）
                                </span>
                              ) : (
                                (ch.models || []).map((m) => (
                                  <span
                                    key={m}
                                    className="rounded bg-slate-100 px-1.5 py-0.5 text-[11px] text-slate-700 ring-1 ring-slate-200/70 dark:bg-slate-800 dark:text-slate-200 dark:ring-0"
                                  >
                                    {m}
                                  </span>
                                ))
                              )}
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
                                  resetModalPreview();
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
                                    modelsText: (ch.models || []).join(", "),
                                    manualModelInput: "",
                                    saveAsDraft: ch.status === 2,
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
                onClick={closeChannelModal}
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

              <div className="rounded-xl border border-slate-200 bg-slate-50/70 p-3 dark:border-slate-800 dark:bg-[#090d16]">
                <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <div className="flex flex-wrap items-center gap-2 font-medium text-slate-700 dark:text-slate-200">
                      <span>对外开放模型列表 ({modalModels.length})</span>
                      {modalUnpricedModels.length > 0 && (
                        <span className="rounded bg-amber-50 px-1.5 py-0.5 text-[10px] font-medium text-amber-700 ring-1 ring-amber-200 dark:bg-amber-500/15 dark:text-amber-300 dark:ring-amber-500/30">
                          {modalUnpricedModels.length} 个未定价
                        </span>
                      )}
                    </div>
                    <div className="text-[10px] text-slate-500 dark:text-slate-400">
                      支持先从上游实时拉取并勾选，或手工回车/逗号粘贴添加（Azure Deployment 建议手填并配下方映射）
                    </div>
                  </div>
                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      disabled={previewLoading}
                      onClick={() => void handleModalPreviewModels()}
                      className="inline-flex items-center gap-1 rounded-lg border border-indigo-200 bg-indigo-50 px-2.5 py-1 text-[11px] font-semibold text-indigo-700 hover:bg-indigo-100 disabled:opacity-50 dark:border-indigo-500/40 dark:bg-indigo-500/20 dark:text-indigo-200"
                    >
                      <DownloadCloud className={`h-3.5 w-3.5 ${previewLoading ? "animate-bounce" : ""}`} />
                      {previewLoading ? "正在拉取..." : "从上游拉取模型"}
                    </button>
                    {modalModels.length > 0 && (
                      <button
                        type="button"
                        onClick={() => setModal((prev) => ({ ...prev, modelsText: "" }))}
                        className="rounded-lg border border-slate-200 bg-white px-2 py-1 text-[11px] text-slate-500 hover:text-rose-600 dark:border-slate-700 dark:bg-[#0f1624] dark:text-slate-400"
                      >
                        清空
                      </button>
                    )}
                  </div>
                </div>

                {/* Selected Model Chips */}
                {modalModels.length > 0 ? (
                  <div className="mb-2 flex max-h-28 flex-wrap gap-1.5 overflow-y-auto rounded-lg border border-slate-200 bg-white p-2 dark:border-slate-800 dark:bg-[#0f1624]">
                    {modalModels.map((m) => {
                      const unpriced = !pricedLowerSet.has(m.toLowerCase());
                      return (
                        <span
                          key={m}
                          className={`inline-flex items-center gap-1 rounded-md border px-2 py-0.5 font-mono text-[11px] ${
                            unpriced
                              ? "border-amber-200 bg-amber-50/70 text-amber-800 dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-200"
                              : "border-slate-200 bg-slate-50 text-slate-700 dark:border-slate-700 dark:bg-slate-800/80 dark:text-slate-200"
                          }`}
                          title={unpriced ? "尚未配置计费单价，保存后可一键补录默认计费" : "已配置模型单价"}
                        >
                          {m}
                          {unpriced && <span className="h-1.5 w-1.5 rounded-full bg-amber-500" />}
                          <button
                            type="button"
                            onClick={() => removeModelFromForm(m)}
                            className="ml-0.5 rounded text-slate-400 hover:text-rose-500"
                          >
                            <X className="h-3 w-3" />
                          </button>
                        </span>
                      );
                    })}
                  </div>
                ) : (
                  <div className="mb-2 rounded-lg border border-dashed border-slate-300 bg-white px-3 py-2 text-[11px] text-slate-400 dark:border-slate-700 dark:bg-[#0f1624]">
                    暂未选择模型。点击右上角「从上游拉取模型」自动探测，或在下方手动输入。
                  </div>
                )}

                {/* Quick Manual Add / Comma Paste */}
                <div className="flex items-center gap-2">
                  <input
                    value={modal.manualModelInput}
                    onChange={(e) => setModal({ ...modal, manualModelInput: e.target.value })}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") {
                        e.preventDefault();
                        addManualModelsToForm();
                      }
                    }}
                    placeholder="手动输入模型名（支持英文逗号批量粘贴，回车添加，如 gpt-4o, deepseek-r1）"
                    className="flex-1 rounded-lg border border-slate-300 bg-white px-3 py-1.5 font-mono text-[11px] text-slate-900 outline-none focus:border-indigo-500 dark:border-slate-700 dark:bg-[#0f1624] dark:text-slate-100"
                  />
                  <button
                    type="button"
                    onClick={addManualModelsToForm}
                    className="inline-flex items-center gap-1 rounded-lg border border-slate-200 bg-white px-2.5 py-1.5 text-[11px] font-medium text-slate-700 hover:bg-slate-100 dark:border-slate-700 dark:bg-[#0f1624] dark:text-slate-200"
                  >
                    <Plus className="h-3 w-3" />
                    添加
                  </button>
                </div>

                {previewError && (
                  <div className="mt-2 rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-[11px] text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-300">
                    {previewError}
                  </div>
                )}

                {/* Inline Upstream Discovery Picker */}
                {previewResult && (() => {
                  const addedSet = new Set((previewResult.added_models || []).map((m) => m.toLowerCase()));
                  const unpricedSet = new Set((previewResult.unpriced_models || []).map((m) => m.toLowerCase()));
                  const checkedSet = new Set(previewChecked);
                  const q = previewQuery.trim().toLowerCase();
                  const visibleModels = previewResult.models.filter((m) => {
                    if (q && !m.toLowerCase().includes(q)) return false;
                    if (previewFilter === "added") return addedSet.has(m.toLowerCase());
                    if (previewFilter === "selected") return checkedSet.has(m);
                    if (previewFilter === "unpriced") return unpricedSet.has(m.toLowerCase());
                    return true;
                  });
                  return (
                    <div className="mt-3 space-y-2 rounded-xl border border-indigo-200 bg-white p-3 dark:border-indigo-500/30 dark:bg-[#0f1624]">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="text-[11px] font-medium text-slate-700 dark:text-slate-200">
                          {previewResult.message}
                        </div>
                        <button
                          type="button"
                          onClick={resetModalPreview}
                          className="text-[11px] text-slate-400 hover:text-slate-700 dark:hover:text-slate-200"
                        >
                          收起
                        </button>
                      </div>
                      {previewResult.probe_target && (
                        <div className="truncate font-mono text-[10px] text-slate-400" title={previewResult.probe_target}>
                          探测地址: {previewResult.probe_target}
                        </div>
                      )}
                      {previewResult.warning && (
                        <div className="flex items-start gap-1.5 rounded-lg border border-amber-200 bg-amber-50 px-2.5 py-2 text-[11px] text-amber-800 dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-200">
                          <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
                          <span>{previewResult.warning}</span>
                        </div>
                      )}

                      <div className="flex flex-wrap items-center gap-2">
                        <div className="relative min-w-[160px] flex-1">
                          <Search className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-slate-400" />
                          <input
                            value={previewQuery}
                            onChange={(e) => setPreviewQuery(e.target.value)}
                            placeholder="搜索上游模型..."
                            className="w-full rounded-lg border border-slate-200 bg-slate-50 py-1.5 pl-8 pr-2.5 text-[11px] text-slate-800 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                          />
                        </div>
                        <div className="inline-flex rounded-lg border border-slate-200 bg-slate-50 p-0.5 text-[10px] dark:border-slate-700 dark:bg-[#090d16]">
                          {(
                            [
                              { k: "all", label: `全部(${previewResult.models.length})` },
                              { k: "added", label: `新增(${(previewResult.added_models || []).length})` },
                              { k: "selected", label: `已勾(${previewChecked.length})` },
                              { k: "unpriced", label: `未定价(${(previewResult.unpriced_models || []).length})` },
                            ] as const
                          ).map((tab) => (
                            <button
                              key={tab.k}
                              type="button"
                              onClick={() => setPreviewFilter(tab.k)}
                              className={`rounded px-2 py-0.5 font-medium ${
                                previewFilter === tab.k
                                  ? "bg-indigo-600 text-white"
                                  : "text-slate-600 hover:text-slate-900 dark:text-slate-400"
                              }`}
                            >
                              {tab.label}
                            </button>
                          ))}
                        </div>
                      </div>

                      <div className="flex flex-wrap items-center justify-between gap-2 text-[10px] text-slate-500">
                        <div className="flex items-center gap-2">
                          <button
                            type="button"
                            onClick={() => setPreviewChecked(Array.from(new Set([...previewChecked, ...visibleModels])))}
                            className="font-medium text-indigo-600 hover:underline dark:text-indigo-400"
                          >
                            全选当前 ({visibleModels.length})
                          </button>
                          <button
                            type="button"
                            onClick={() => setPreviewChecked(previewResult.added_models || [])}
                            className="font-medium text-emerald-600 hover:underline dark:text-emerald-400"
                          >
                            仅选新增
                          </button>
                          <button
                            type="button"
                            onClick={() => setPreviewChecked([])}
                            className="hover:underline"
                          >
                            清空勾选
                          </button>
                        </div>
                        <span>已勾选 {previewChecked.length} 项</span>
                      </div>

                      <div className="max-h-48 divide-y divide-slate-100 overflow-y-auto rounded-lg border border-slate-200 bg-slate-50/50 dark:divide-slate-800 dark:border-slate-800 dark:bg-[#090d16]">
                        {visibleModels.length === 0 ? (
                          <div className="px-3 py-4 text-center text-[11px] text-slate-400">无匹配模型</div>
                        ) : (
                          visibleModels.map((m) => {
                            const checked = checkedSet.has(m);
                            const isAdded = addedSet.has(m.toLowerCase());
                            const isUnpriced = unpricedSet.has(m.toLowerCase());
                            return (
                              <div
                                key={m}
                                className="flex items-center justify-between gap-2 px-2.5 py-1.5 hover:bg-slate-100/70 dark:hover:bg-slate-800/40"
                              >
                                <label className="flex min-w-0 flex-1 cursor-pointer items-center gap-2">
                                  <input
                                    type="checkbox"
                                    checked={checked}
                                    onChange={() =>
                                      setPreviewChecked((prev) =>
                                        prev.includes(m) ? prev.filter((x) => x !== m) : [...prev, m],
                                      )
                                    }
                                    className="h-3.5 w-3.5 rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
                                  />
                                  <span className="truncate font-mono text-[11px] text-slate-800 dark:text-slate-100" title={m}>
                                    {m}
                                  </span>
                                  {isAdded && (
                                    <span className="shrink-0 rounded bg-emerald-50 px-1.5 py-0.2 text-[9px] font-semibold text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300">
                                      +新增
                                    </span>
                                  )}
                                  {isUnpriced && (
                                    <span className="shrink-0 rounded bg-amber-50 px-1.5 py-0.2 text-[9px] text-amber-700 dark:bg-amber-500/15 dark:text-amber-300">
                                      未定价
                                    </span>
                                  )}
                                </label>
                                <button
                                  type="button"
                                  onClick={() => addQuickMappingFromPreview(m)}
                                  title="将其设为 model_mapping 上游目标并生成标准别名"
                                  className="inline-flex shrink-0 items-center gap-0.5 rounded border border-slate-200 bg-white px-1.5 py-0.5 text-[10px] text-slate-600 hover:border-indigo-300 hover:text-indigo-600 dark:border-slate-700 dark:bg-[#0f1624] dark:text-slate-300"
                                >
                                  <ArrowRight className="h-2.5 w-2.5" />
                                  设为映射
                                </button>
                              </div>
                            );
                          })
                        )}
                      </div>

                      <div className="flex flex-wrap items-center justify-end gap-2 pt-1">
                        <button
                          type="button"
                          disabled={previewChecked.length === 0}
                          onClick={() => applyPreviewSelection("merge")}
                          className="rounded-lg bg-indigo-600 px-3 py-1.5 text-[11px] font-semibold text-white hover:bg-indigo-500 disabled:opacity-40"
                        >
                          合并勾选到表单 (+{previewChecked.length})
                        </button>
                        <button
                          type="button"
                          disabled={previewChecked.length === 0}
                          onClick={() => applyPreviewSelection("replace")}
                          className="rounded-lg border border-indigo-200 bg-indigo-50 px-3 py-1.5 text-[11px] font-medium text-indigo-700 hover:bg-indigo-100 disabled:opacity-40 dark:border-indigo-500/40 dark:bg-indigo-500/15 dark:text-indigo-200"
                        >
                          替换表单模型
                        </button>
                      </div>
                    </div>
                  );
                })()}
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
              <div className="flex flex-wrap items-center justify-between gap-3 pt-2">
                <label className="inline-flex cursor-pointer items-center gap-2 text-[11px] text-slate-600 dark:text-slate-300">
                  <input
                    type="checkbox"
                    checked={modal.saveAsDraft}
                    onChange={(e) => setModal({ ...modal, saveAsDraft: e.target.checked })}
                    className="h-3.5 w-3.5 rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
                  />
                  <span>保存为停用草稿（允许暂不绑定模型，稍后再同步并启用）</span>
                </label>
                <div className="flex justify-end gap-2">
                  <button
                    type="button"
                    onClick={closeChannelModal}
                    className="rounded-lg border border-slate-200 px-4 py-2 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                  >
                    取消
                  </button>
                  <button
                    type="submit"
                    disabled={saving}
                    className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
                  >
                    {saving ? "保存中..." : modal.saveAsDraft ? "保存草稿" : "保存渠道"}
                  </button>
                </div>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Discover / Diff-Sync Upstream Models Modal */}
      {discoverModal && (() => {
        const addedSet = new Set((discoverModal.added_models || []).map((m) => m.toLowerCase()));
        const existingList = discoverModal.existing_models || [];
        const existingSet = new Set(existingList.map((m) => m.toLowerCase()));
        const removedList = discoverModal.removed_models || [];
        const removedSet = new Set(removedList.map((m) => m.toLowerCase()));
        const unpricedSet = new Set((discoverModal.unpriced_models || []).map((m) => m.toLowerCase()));
        const selectedSet = new Set(discoverSelected);

        // Union of upstream models + removed existing models (so user can inspect/keep/drop stale ones).
        const unionList: string[] = [];
        const seenUnion = new Set<string>();
        for (const m of [...discoverModal.models, ...removedList]) {
          const lk = m.toLowerCase();
          if (seenUnion.has(lk)) continue;
          seenUnion.add(lk);
          unionList.push(m);
        }

        const q = discoverQuery.trim().toLowerCase();
        const visibleList = unionList.filter((m) => {
          const lk = m.toLowerCase();
          if (q && !lk.includes(q)) return false;
          if (discoverFilter === "added") return addedSet.has(lk);
          if (discoverFilter === "existing") return existingSet.has(lk) && !removedSet.has(lk);
          if (discoverFilter === "removed") return removedSet.has(lk);
          if (discoverFilter === "unpriced") return unpricedSet.has(lk);
          return true;
        });

        const draftCount = Object.keys(discoverMappingDrafts).length;

        return (
          <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-900/45 px-4 backdrop-blur-xs dark:bg-black/70">
            <div className="max-h-[92vh] w-full max-w-2xl overflow-y-auto rounded-2xl border border-slate-200 bg-white p-6 shadow-2xl dark:border-slate-700 dark:bg-[#0f1624]">
              <div className="mb-3 flex items-start justify-between gap-3">
                <div>
                  <h2 className="text-lg font-semibold text-slate-900 dark:text-white">
                    同步上游模型 · #{discoverModal.channel_id} {discoverModal.channel_name}
                  </h2>
                  <p className="mt-0.5 text-xs text-slate-600 dark:text-slate-400">{discoverModal.message}</p>
                  {discoverModal.probe_target && (
                    <div className="mt-0.5 truncate font-mono text-[10px] text-slate-400" title={discoverModal.probe_target}>
                      探测端点: {discoverModal.probe_target}
                    </div>
                  )}
                </div>
                <button
                  type="button"
                  onClick={() => setDiscoverModal(null)}
                  className="text-slate-400 hover:text-slate-700 dark:hover:text-white"
                >
                  <X className="h-5 w-5" />
                </button>
              </div>

              {discoverModal.warning && (
                <div className="mb-3 flex items-start gap-2 rounded-xl border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-800 dark:border-amber-500/30 dark:bg-amber-500/10 dark:text-amber-200">
                  <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />
                  <span>{discoverModal.warning}</span>
                </div>
              )}

              {/* Sync Mode & Diff Filter Controls */}
              {!discoverModal.applied && (
                <div className="mb-3 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-slate-200 bg-slate-50 p-2.5 text-xs dark:border-slate-800 dark:bg-[#090d16]">
                  <div className="flex items-center gap-1.5">
                    <span className="text-[11px] font-medium text-slate-500 dark:text-slate-400">同步模式：</span>
                    <button
                      type="button"
                      onClick={() => switchDiscoverMode("merge")}
                      className={`rounded-lg px-2.5 py-1 text-[11px] font-medium transition ${
                        discoverMode === "merge"
                          ? "bg-indigo-600 text-white"
                          : "border border-slate-200 bg-white text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:bg-[#0f1624] dark:text-slate-300"
                      }`}
                    >
                      增量合并 (保留已有)
                    </button>
                    <button
                      type="button"
                      onClick={() => switchDiscoverMode("replace")}
                      className={`rounded-lg px-2.5 py-1 text-[11px] font-medium transition ${
                        discoverMode === "replace"
                          ? "bg-indigo-600 text-white"
                          : "border border-slate-200 bg-white text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:bg-[#0f1624] dark:text-slate-300"
                      }`}
                    >
                      按勾选覆盖 (可清理下架)
                    </button>
                  </div>
                  <span className="text-[11px] text-slate-500">
                    已勾选 <strong className="text-indigo-600 dark:text-indigo-300">{discoverSelected.length}</strong> 项
                    {draftCount > 0 ? ` · 待写入 ${draftCount} 条别名映射` : ""}
                  </span>
                </div>
              )}

              {/* Search & Diff Tabs */}
              <div className="mb-2.5 flex flex-wrap items-center gap-2 text-xs">
                <div className="relative min-w-[180px] flex-1">
                  <Search className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-slate-400" />
                  <input
                    value={discoverQuery}
                    onChange={(e) => setDiscoverQuery(e.target.value)}
                    placeholder="过滤模型 ID..."
                    className="w-full rounded-lg border border-slate-200 bg-slate-50 py-1.5 pl-8 pr-3 text-xs text-slate-800 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                  />
                </div>
                <div className="inline-flex flex-wrap rounded-lg border border-slate-200 bg-slate-50 p-0.5 text-[11px] dark:border-slate-700 dark:bg-[#090d16]">
                  {(
                    [
                      { k: "all", label: `全部(${unionList.length})` },
                      { k: "added", label: `+新增(${(discoverModal.added_models || []).length})` },
                      { k: "existing", label: `已有(${Math.max(0, existingList.length - removedList.length)})` },
                      { k: "removed", label: `已移除(${removedList.length})` },
                      { k: "unpriced", label: `未定价(${(discoverModal.unpriced_models || []).length})` },
                    ] as const
                  ).map((tab) => (
                    <button
                      key={tab.k}
                      type="button"
                      onClick={() => setDiscoverFilter(tab.k)}
                      className={`rounded px-2 py-0.5 font-medium ${
                        discoverFilter === tab.k
                          ? "bg-indigo-600 text-white"
                          : "text-slate-600 hover:text-slate-900 dark:text-slate-400"
                      }`}
                    >
                      {tab.label}
                    </button>
                  ))}
                </div>
              </div>

              {!discoverModal.applied && (
                <div className="mb-2 flex items-center justify-between text-[11px] text-slate-500">
                  <div className="flex items-center gap-2.5">
                    <button
                      type="button"
                      onClick={() => setDiscoverSelected(Array.from(new Set([...discoverSelected, ...visibleList])))}
                      className="font-medium text-indigo-600 hover:underline dark:text-indigo-400"
                    >
                      全选当前可见 ({visibleList.length})
                    </button>
                    <button
                      type="button"
                      onClick={() => setDiscoverSelected(discoverModal.added_models || [])}
                      className="font-medium text-emerald-600 hover:underline dark:text-emerald-400"
                    >
                      仅选新增
                    </button>
                    <button type="button" onClick={() => setDiscoverSelected([])} className="hover:underline">
                      清空勾选
                    </button>
                  </div>
                  <span className="text-[10px]">
                    {discoverMode === "merge"
                      ? "合并模式将保留现有模型并追加勾选项"
                      : "覆盖模式将渠道模型列表精确设为勾选项"}
                  </span>
                </div>
              )}

              <div className="max-h-72 divide-y divide-slate-100 overflow-y-auto rounded-xl border border-slate-200 bg-slate-50 dark:divide-slate-800 dark:border-slate-800 dark:bg-[#090d16]">
                {visibleList.length === 0 ? (
                  <div className="px-4 py-8 text-center text-xs text-slate-400">当前筛选下无匹配模型</div>
                ) : (
                  visibleList.map((m) => {
                    const lk = m.toLowerCase();
                    const isAdded = addedSet.has(lk);
                    const isRemoved = removedSet.has(lk);
                    const isUnpriced = unpricedSet.has(lk);
                    const checked = selectedSet.has(m);
                    const alias = discoverMappingDrafts[m];
                    const isEditingAlias = discoverAliasFor === m;
                    return (
                      <div key={m} className="px-3 py-2 hover:bg-white/80 dark:hover:bg-slate-800/40">
                        <div className="flex items-center justify-between gap-2">
                          <label className="flex min-w-0 flex-1 cursor-pointer items-center gap-2">
                            {!discoverModal.applied && (
                              <input
                                type="checkbox"
                                checked={checked}
                                onChange={() =>
                                  setDiscoverSelected((prev) =>
                                    prev.includes(m) ? prev.filter((x) => x !== m) : [...prev, m],
                                  )
                                }
                                className="h-3.5 w-3.5 rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
                              />
                            )}
                            <span className="truncate font-mono text-[11px] font-medium text-slate-800 dark:text-slate-100" title={m}>
                              {m}
                            </span>
                            {isAdded && (
                              <span className="shrink-0 rounded bg-emerald-50 px-1.5 py-0.5 text-[10px] font-semibold text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300">
                                +新增
                              </span>
                            )}
                            {isRemoved && (
                              <span className="shrink-0 rounded bg-rose-50 px-1.5 py-0.5 text-[10px] font-medium text-rose-700 dark:bg-rose-500/15 dark:text-rose-300">
                                上游已移除
                              </span>
                            )}
                            {!isAdded && !isRemoved && (
                              <span className="shrink-0 rounded bg-slate-200/70 px-1.5 py-0.5 text-[10px] text-slate-600 dark:bg-slate-800 dark:text-slate-400">
                                已存在
                              </span>
                            )}
                            {isUnpriced && (
                              <span className="shrink-0 rounded bg-amber-50 px-1.5 py-0.5 text-[10px] text-amber-700 dark:bg-amber-500/15 dark:text-amber-300">
                                未定价
                              </span>
                            )}
                            {alias && (
                              <span className="inline-flex shrink-0 items-center gap-1 rounded bg-indigo-50 px-1.5 py-0.5 font-mono text-[10px] text-indigo-700 dark:bg-indigo-500/20 dark:text-indigo-200">
                                别名: {alias}
                                <ArrowRight className="h-2.5 w-2.5" />
                                上游
                              </span>
                            )}
                          </label>
                          {!discoverModal.applied && !isRemoved && (
                            <button
                              type="button"
                              onClick={() => {
                                if (isEditingAlias) {
                                  setDiscoverAliasFor(null);
                                } else {
                                  setDiscoverAliasFor(m);
                                  setDiscoverAliasInput(alias || suggestStandardModelAlias(m));
                                }
                              }}
                              className="shrink-0 rounded border border-slate-200 bg-white px-2 py-0.5 text-[10px] text-slate-600 hover:border-indigo-300 hover:text-indigo-600 dark:border-slate-700 dark:bg-[#0f1624] dark:text-slate-300"
                            >
                              {alias ? "修改别名" : "设别名映射"}
                            </button>
                          )}
                        </div>
                        {isEditingAlias && !discoverModal.applied && (
                          <div className="mt-2 flex items-center gap-2 pl-5 text-[11px]">
                            <input
                              value={discoverAliasInput}
                              onChange={(e) => setDiscoverAliasInput(e.target.value)}
                              placeholder="对外标准模型名（如 deepseek-r1）"
                              className="flex-1 rounded-lg border border-indigo-300 bg-white px-2.5 py-1 font-mono text-slate-900 outline-none focus:border-indigo-500 dark:border-indigo-500/50 dark:bg-[#0f1624] dark:text-white"
                            />
                            <button
                              type="button"
                              onClick={() => {
                                const trimmed = discoverAliasInput.trim();
                                if (trimmed) {
                                  setDiscoverMappingDrafts((prev) => ({ ...prev, [m]: trimmed }));
                                  setDiscoverSelected((prev) => (prev.includes(m) ? prev : [...prev, m]));
                                }
                                setDiscoverAliasFor(null);
                              }}
                              className="rounded-lg bg-indigo-600 px-2.5 py-1 font-medium text-white hover:bg-indigo-500"
                            >
                              确定
                            </button>
                            {alias && (
                              <button
                                type="button"
                                onClick={() => {
                                  setDiscoverMappingDrafts((prev) => {
                                    const next = { ...prev };
                                    delete next[m];
                                    return next;
                                  });
                                  setDiscoverAliasFor(null);
                                }}
                                className="rounded-lg border border-rose-200 px-2 py-1 text-rose-600 hover:bg-rose-50 dark:border-rose-500/30 dark:text-rose-300"
                              >
                                移除映射
                              </button>
                            )}
                          </div>
                        )}
                      </div>
                    );
                  })
                )}
              </div>

              {/* Footer Controls */}
              <div className="mt-4 flex flex-wrap items-center justify-between gap-3 text-xs">
                {!discoverModal.applied ? (
                  <label className="inline-flex cursor-pointer items-center gap-2 text-[11px] text-slate-600 dark:text-slate-300">
                    <input
                      type="checkbox"
                      checked={discoverAutoCreatePricings}
                      onChange={(e) => setDiscoverAutoCreatePricings(e.target.checked)}
                      className="h-3.5 w-3.5 rounded border-slate-300 text-indigo-600 focus:ring-indigo-500"
                    />
                    <span>同步时自动为未定价模型创建默认计费草稿</span>
                  </label>
                ) : (discoverModal.unpriced_models || []).length > 0 ? (
                  <button
                    type="button"
                    disabled={creatingPricings}
                    onClick={() => void handleEnsureDefaultPricings(discoverModal.unpriced_models || [], true)}
                    className="inline-flex items-center gap-1 rounded-lg bg-amber-600 px-3 py-1.5 text-[11px] font-semibold text-white hover:bg-amber-500 disabled:opacity-50"
                  >
                    <Sparkles className="h-3.5 w-3.5" />
                    {creatingPricings
                      ? "补录中..."
                      : `一键补录 ${(discoverModal.unpriced_models || []).length} 个未定价模型默认计费`}
                  </button>
                ) : (
                  <span className="text-[11px] text-emerald-600 dark:text-emerald-400">
                    所有已同步模型均已配置计费单价
                  </span>
                )}

                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={() => setDiscoverModal(null)}
                    className="rounded-lg border border-slate-200 px-4 py-2 text-slate-600 hover:bg-slate-100 dark:border-slate-700 dark:text-slate-300 dark:hover:bg-slate-800"
                  >
                    关闭
                  </button>
                  {!discoverModal.applied && (
                    <button
                      type="button"
                      disabled={saving || (discoverSelected.length === 0 && draftCount === 0)}
                      onClick={() => void handleApplyDiscover()}
                      className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
                    >
                      {saving
                        ? "同步中..."
                        : discoverMode === "replace"
                          ? `覆盖同步 (${discoverSelected.length} 个模型)`
                          : `合并选中 (${discoverSelected.length} 个模型)`}
                    </button>
                  )}
                </div>
              </div>
            </div>
          </div>
        );
      })()}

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
