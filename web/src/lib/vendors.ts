export type VendorKey =
  | "azure"
  | "cmcc"
  | "private"
  | "openai"
  | "anthropic"
  | "deepseek"
  | "openai_compat";

export interface VendorMeta {
  key: VendorKey;
  label: string;
  shortLabel: string;
  badgeClass: string;
  defaultRegion: string;
}

export const VENDOR_META: Record<VendorKey, VendorMeta> = {
  azure: {
    key: "azure",
    label: "微软云 Azure",
    shortLabel: "Azure",
    badgeClass:
      "border-sky-200 bg-sky-50 text-sky-700 dark:border-sky-500/30 dark:bg-sky-500/15 dark:text-sky-300",
    defaultRegion: "eastasia",
  },
  cmcc: {
    key: "cmcc",
    label: "中国移动云",
    shortLabel: "移动云",
    badgeClass:
      "border-teal-200 bg-teal-50 text-teal-700 dark:border-teal-500/30 dark:bg-teal-500/15 dark:text-teal-300",
    defaultRegion: "呼和浩特池",
  },
  private: {
    key: "private",
    label: "私有云",
    shortLabel: "私有云",
    badgeClass:
      "border-violet-200 bg-violet-50 text-violet-700 dark:border-violet-500/30 dark:bg-violet-500/15 dark:text-violet-300",
    defaultRegion: "深圳A100",
  },
  openai: {
    key: "openai",
    label: "OpenAI",
    shortLabel: "OpenAI",
    badgeClass:
      "border-emerald-200 bg-emerald-50 text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-500/15 dark:text-emerald-300",
    defaultRegion: "global",
  },
  anthropic: {
    key: "anthropic",
    label: "Anthropic",
    shortLabel: "Anthropic",
    badgeClass:
      "border-amber-200 bg-amber-50 text-amber-700 dark:border-amber-500/30 dark:bg-amber-500/15 dark:text-amber-300",
    defaultRegion: "us-east",
  },
  deepseek: {
    key: "deepseek",
    label: "DeepSeek",
    shortLabel: "DeepSeek",
    badgeClass:
      "border-blue-200 bg-blue-50 text-blue-700 dark:border-blue-500/30 dark:bg-blue-500/15 dark:text-blue-300",
    defaultRegion: "cn-east",
  },
  openai_compat: {
    key: "openai_compat",
    label: "OpenAI 兼容",
    shortLabel: "兼容协议",
    badgeClass:
      "border-slate-200 bg-slate-100 text-slate-700 dark:border-slate-700 dark:bg-slate-800 dark:text-slate-300",
    defaultRegion: "custom",
  },
};

export function normalizeVendorKey(vendor?: string, providerType?: string): VendorKey {
  const v = (vendor || "").trim().toLowerCase();
  if (v in VENDOR_META) {
    return v as VendorKey;
  }
  const p = (providerType || "").trim().toLowerCase();
  if (p === "azure_openai") return "azure";
  if (p === "anthropic") return "anthropic";
  if (p === "openai") return "openai";
  return "openai_compat";
}

export function getVendorMeta(vendor?: string, providerType?: string): VendorMeta {
  return VENDOR_META[normalizeVendorKey(vendor, providerType)];
}

export interface VendorPreset {
  id: VendorKey;
  title: string;
  subtitle: string;
  nameTemplate: string;
  vendor: VendorKey;
  region: string;
  provider_type: "openai" | "azure_openai" | "anthropic" | "mock";
  api_version: string;
  base_url: string;
  models: string[];
  model_mapping: Record<string, string>;
  priority: number;
}

export const LOCAL_MOCK_URL = "http://127.0.0.1:19090";

export const VENDOR_PRESETS: VendorPreset[] = [
  {
    id: "azure",
    title: "微软云 Azure OpenAI",
    subtitle: "api-key 鉴权 · /openai/deployments/{id}",
    nameTemplate: "微软云 Azure-东亚池",
    vendor: "azure",
    region: "eastasia",
    provider_type: "azure_openai",
    api_version: "2024-10-21",
    base_url: "https://your-resource.openai.azure.com",
    models: ["gpt-4o", "gpt-4o-mini", "text-embedding-3-small", "dall-e-3"],
    model_mapping: {
      "gpt-4o": "gpt-4o-eastasia-deploy",
      "text-embedding-3-small": "embed-small-deploy",
    },
    priority: 20,
  },
  {
    id: "cmcc",
    title: "中国移动云 MaaS",
    subtitle: "移动云算力池 · Bearer 鉴权与模型别名映射",
    nameTemplate: "中国移动云-呼和浩特池",
    vendor: "cmcc",
    region: "呼和浩特池",
    provider_type: "openai",
    api_version: "",
    base_url: "https://maas.ecloud.10086.cn/v1",
    models: ["deepseek-v3", "deepseek-r1", "qwen-max", "glm-4-plus"],
    model_mapping: {
      "deepseek-r1": "DeepSeek-R1-Distill-671B",
      "qwen-max": "Qwen2.5-Max-Prod",
    },
    priority: 15,
  },
  {
    id: "private",
    title: "私有云 vLLM / SGLang",
    subtitle: "内网 GPU 集群 · 支持模型权重路径映射",
    nameTemplate: "私有云 vLLM-深圳A100",
    vendor: "private",
    region: "深圳A100",
    provider_type: "openai",
    api_version: "",
    base_url: "http://10.0.1.8:8000",
    models: ["qwen2.5-72b-instruct", "deepseek-r1", "bge-m3", "bge-reranker-v2-m3"],
    model_mapping: {
      "qwen2.5-72b-instruct": "Qwen/Qwen2.5-72B-Instruct-AWQ",
      "deepseek-r1": "deepseek-ai/DeepSeek-R1",
    },
    priority: 12,
  },
  {
    id: "anthropic",
    title: "Anthropic Claude",
    subtitle: "原生 /v1/messages · x-api-key + 双向工具链",
    nameTemplate: "Anthropic Claude 主线",
    vendor: "anthropic",
    region: "us-east",
    provider_type: "anthropic",
    api_version: "",
    base_url: "https://api.anthropic.com",
    models: ["claude-3-5-sonnet"],
    model_mapping: {},
    priority: 10,
  },
  {
    id: "openai",
    title: "OpenAI 标准 / 兼容",
    subtitle: "Bearer 协议 · Chat / Multimodal 全模态",
    nameTemplate: "OpenAI 标准渠道",
    vendor: "openai",
    region: "global",
    provider_type: "openai",
    api_version: "",
    base_url: "https://api.openai.com",
    models: ["gpt-4o", "gpt-4o-mini", "text-embedding-3-small", "dall-e-3", "tts-1", "whisper-1"],
    model_mapping: {},
    priority: 10,
  },
];

export const MODEL_TYPE_LABELS: Record<string, string> = {
  chat: "文本 / 多模态对话",
  embedding: "向量检索 Embedding",
  rerank: "RAG 精排 Rerank",
  image: "文生图 Image",
  audio_tts: "语音合成 TTS",
  audio_stt: "语音识别 STT",
};
