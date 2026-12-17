"use client";

import type { ModelCatalogItem } from "@/lib/types";

export type ModelBrandKey =
  | "anthropic"
  | "openai"
  | "deepseek"
  | "qwen"
  | "google"
  | "zhipu"
  | "minimax"
  | "moonshot"
  | "baai"
  | "meta"
  | "mistral"
  | "xai"
  | "tencent"
  | "bytedance"
  | "stepfun"
  | "xiaomi"
  | "unknown";

export interface ModelBrandMeta {
  key: ModelBrandKey;
  label: string;
  order: number;
  tintBg: string;
  tintText: string;
}

export const MODEL_BRAND_META: Record<ModelBrandKey, ModelBrandMeta> = {
  anthropic: {
    key: "anthropic",
    label: "Anthropic",
    order: 1,
    tintBg: "bg-orange-50 dark:bg-orange-500/15",
    tintText: "text-orange-600 dark:text-orange-400",
  },
  openai: {
    key: "openai",
    label: "OpenAI",
    order: 2,
    tintBg: "bg-emerald-50 dark:bg-emerald-500/15",
    tintText: "text-emerald-600 dark:text-emerald-400",
  },
  deepseek: {
    key: "deepseek",
    label: "DeepSeek",
    order: 3,
    tintBg: "bg-blue-50 dark:bg-blue-500/15",
    tintText: "text-blue-600 dark:text-blue-400",
  },
  google: {
    key: "google",
    label: "Google",
    order: 4,
    tintBg: "bg-sky-50 dark:bg-sky-500/15",
    tintText: "text-sky-600 dark:text-sky-400",
  },
  qwen: {
    key: "qwen",
    label: "Qwen",
    order: 5,
    tintBg: "bg-violet-50 dark:bg-violet-500/15",
    tintText: "text-violet-600 dark:text-violet-400",
  },
  zhipu: {
    key: "zhipu",
    label: "Z.ai / 智谱",
    order: 6,
    tintBg: "bg-indigo-50 dark:bg-indigo-500/15",
    tintText: "text-indigo-600 dark:text-indigo-400",
  },
  minimax: {
    key: "minimax",
    label: "MiniMax",
    order: 7,
    tintBg: "bg-rose-50 dark:bg-rose-500/15",
    tintText: "text-rose-600 dark:text-rose-400",
  },
  moonshot: {
    key: "moonshot",
    label: "Moonshot AI",
    order: 8,
    tintBg: "bg-slate-100 dark:bg-slate-700/60",
    tintText: "text-slate-800 dark:text-slate-200",
  },
  baai: {
    key: "baai",
    label: "BAAI",
    order: 9,
    tintBg: "bg-teal-50 dark:bg-teal-500/15",
    tintText: "text-teal-600 dark:text-teal-400",
  },
  meta: {
    key: "meta",
    label: "Meta",
    order: 10,
    tintBg: "bg-blue-50 dark:bg-blue-500/15",
    tintText: "text-blue-600 dark:text-blue-400",
  },
  mistral: {
    key: "mistral",
    label: "Mistral",
    order: 11,
    tintBg: "bg-amber-50 dark:bg-amber-500/15",
    tintText: "text-amber-600 dark:text-amber-400",
  },
  xai: {
    key: "xai",
    label: "xAI",
    order: 12,
    tintBg: "bg-slate-100 dark:bg-slate-700/60",
    tintText: "text-slate-900 dark:text-slate-100",
  },
  tencent: {
    key: "tencent",
    label: "Tencent",
    order: 13,
    tintBg: "bg-sky-50 dark:bg-sky-500/15",
    tintText: "text-sky-600 dark:text-sky-400",
  },
  bytedance: {
    key: "bytedance",
    label: "ByteDance",
    order: 14,
    tintBg: "bg-cyan-50 dark:bg-cyan-500/15",
    tintText: "text-cyan-600 dark:text-cyan-400",
  },
  stepfun: {
    key: "stepfun",
    label: "StepFun",
    order: 15,
    tintBg: "bg-blue-50 dark:bg-blue-500/15",
    tintText: "text-blue-600 dark:text-blue-400",
  },
  xiaomi: {
    key: "xiaomi",
    label: "Xiaomi",
    order: 16,
    tintBg: "bg-orange-50 dark:bg-orange-500/15",
    tintText: "text-orange-600 dark:text-orange-400",
  },
  unknown: {
    key: "unknown",
    label: "未识别厂商",
    order: 99,
    tintBg: "bg-slate-100 dark:bg-slate-800",
    tintText: "text-slate-500 dark:text-slate-400",
  },
};

export function resolveModelBrandKey(item: Pick<ModelCatalogItem, "model" | "provider_owner">): ModelBrandKey {
  const owner = (item.provider_owner || "").trim().toLowerCase();
  const model = (item.model || "").trim().toLowerCase();
  const text = `${owner} ${model}`;

  if (owner.includes("anthropic") || model.includes("claude")) return "anthropic";
  if (
    owner.includes("openai") ||
    /(^|\/)(gpt-|o1\b|o1-|o3\b|o3-|o4-|chatgpt|dall-e|whisper|tts-|text-embedding)/.test(model)
  ) {
    return "openai";
  }
  if (owner.includes("deepseek") || model.includes("deepseek")) return "deepseek";
  if (
    owner.includes("google") ||
    /(^|\/)(gemini|gemma|imagen|veo|palm)/.test(model) ||
    model.includes("gemini-")
  ) {
    return "google";
  }
  if (owner.includes("qwen") || owner.includes("alibaba") || owner.includes("通义") || /(qwen|qwq|qvq)/.test(model)) {
    return "qwen";
  }
  if (
    owner.includes("zhipu") ||
    owner.includes("z.ai") ||
    owner.includes("智谱") ||
    /(^|\/)(glm-|chatglm|cogview|cogvideo|thudm\/)/.test(model) ||
    model.includes("glm-")
  ) {
    return "zhipu";
  }
  if (owner.includes("minimax") || model.includes("minimax") || model.includes("abab")) return "minimax";
  if (owner.includes("moonshot") || owner.includes("kimi") || model.includes("moonshot") || model.includes("kimi")) {
    return "moonshot";
  }
  if (owner.includes("baai") || model.includes("baai/") || /(^|\/)bge-/.test(model)) return "baai";
  if (owner.includes("meta") || model.includes("llama") || model.includes("meta-llama")) return "meta";
  if (owner.includes("mistral") || /(mistral|mixtral|codestral|pixtral)/.test(model)) return "mistral";
  if (owner === "xai" || owner.includes("x.ai") || model.includes("grok")) return "xai";
  if (owner.includes("tencent") || model.includes("hunyuan") || model.includes("tencent/")) return "tencent";
  if (owner.includes("bytedance") || owner.includes("volc") || /(doubao|skylark)/.test(model)) return "bytedance";
  if (owner.includes("stepfun") || /(^|\/)step-/.test(model) || model.includes("stepfun")) return "stepfun";
  if (owner.includes("xiaomi") || /(^|\/)mimo/.test(model) || text.includes("xiaomi")) return "xiaomi";
  return "unknown";
}

export function getModelBrandMeta(item: Pick<ModelCatalogItem, "model" | "provider_owner">): ModelBrandMeta {
  return MODEL_BRAND_META[resolveModelBrandKey(item)];
}

export function ModelBrandIcon({
  brand,
  className = "h-4 w-4",
}: {
  brand: ModelBrandKey;
  className?: string;
}) {
  switch (brand) {
    case "anthropic":
      return (
        <svg viewBox="0 0 24 24" fill="none" className={`${className} text-orange-500`} aria-hidden="true">
          <path
            d="M12 2.5v19M2.5 12h19M5.2 5.2l13.6 13.6M18.8 5.2L5.2 18.8"
            stroke="currentColor"
            strokeWidth="2.2"
            strokeLinecap="round"
          />
        </svg>
      );
    case "openai":
      return (
        <svg viewBox="0 0 24 24" fill="none" className={`${className} text-emerald-600 dark:text-emerald-400`} aria-hidden="true">
          <circle cx="12" cy="12" r="8.5" stroke="currentColor" strokeWidth="1.9" />
          <path
            d="M12 3.5L19 7.8v8.4L12 20.5L5 16.2V7.8L12 3.5Z"
            stroke="currentColor"
            strokeWidth="1.6"
            strokeLinejoin="round"
          />
          <circle cx="12" cy="12" r="2.4" fill="currentColor" />
        </svg>
      );
    case "deepseek":
      return (
        <svg viewBox="0 0 24 24" fill="none" className={`${className} text-blue-600 dark:text-blue-400`} aria-hidden="true">
          <path
            d="M4 13.5c1.5-4.5 5.6-7 10.2-6.3 2.5.4 4.5 1.8 5.8 3.8-1.5 1.1-2.5 2-3.5 3.6-1.4 2.2-3.8 3.4-6.6 3.4-2.8 0-4.9-1.2-5.9-4.5Z"
            fill="currentColor"
            fillOpacity="0.2"
            stroke="currentColor"
            strokeWidth="1.8"
            strokeLinejoin="round"
          />
          <circle cx="14.5" cy="11" r="1.3" fill="currentColor" />
        </svg>
      );
    case "google":
      return (
        <svg viewBox="0 0 24 24" fill="none" className={`${className} text-sky-500`} aria-hidden="true">
          <path
            d="M12 2.5C13.2 8.2 15.8 10.8 21.5 12c-5.7 1.2-8.3 3.8-9.5 9.5-1.2-5.7-3.8-8.3-9.5-9.5 5.7-1.2 8.3-3.8 9.5-9.5Z"
            fill="currentColor"
          />
        </svg>
      );
    case "qwen":
      return (
        <svg viewBox="0 0 24 24" fill="none" className={`${className} text-violet-600 dark:text-violet-400`} aria-hidden="true">
          <polygon
            points="12,2.5 20.5,7.4 20.5,16.6 12,21.5 3.5,16.6 3.5,7.4"
            fill="currentColor"
            fillOpacity="0.18"
            stroke="currentColor"
            strokeWidth="1.9"
            strokeLinejoin="round"
          />
          <circle cx="12" cy="12" r="3" stroke="currentColor" strokeWidth="1.9" />
          <path d="M14.3 14.3L17.5 17.5" stroke="currentColor" strokeWidth="2" strokeLinecap="round" />
        </svg>
      );
    case "zhipu":
      return (
        <svg viewBox="0 0 24 24" fill="none" className={`${className} text-indigo-600 dark:text-indigo-400`} aria-hidden="true">
          <rect x="3" y="3" width="18" height="18" rx="5" fill="currentColor" fillOpacity="0.16" stroke="currentColor" strokeWidth="1.8" />
          <path d="M8 8.5h8l-8 7h8" stroke="currentColor" strokeWidth="2.1" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case "minimax":
      return (
        <svg viewBox="0 0 24 24" fill="none" className={`${className} text-rose-500`} aria-hidden="true">
          <path
            d="M4 14v-4m4 7V7m4 10V5m4 12V7m4 7v-4"
            stroke="currentColor"
            strokeWidth="2.3"
            strokeLinecap="round"
          />
        </svg>
      );
    case "moonshot":
      return (
        <svg viewBox="0 0 24 24" fill="none" className={`${className} text-slate-800 dark:text-slate-200`} aria-hidden="true">
          <path
            d="M19.5 14.5A8 8 0 0 1 9.5 4.5a8 8 0 1 0 10 10Z"
            fill="currentColor"
            fillOpacity="0.2"
            stroke="currentColor"
            strokeWidth="1.9"
            strokeLinejoin="round"
          />
        </svg>
      );
    case "baai":
      return (
        <svg viewBox="0 0 24 24" fill="none" className={`${className} text-teal-600 dark:text-teal-400`} aria-hidden="true">
          <circle cx="12" cy="5.5" r="2.2" fill="currentColor" />
          <circle cx="6" cy="16.5" r="2.2" fill="currentColor" />
          <circle cx="18" cy="16.5" r="2.2" fill="currentColor" />
          <path d="M12 7.7L7.3 14.6M12 7.7l4.7 6.9M8.2 16.5h7.6" stroke="currentColor" strokeWidth="1.7" />
        </svg>
      );
    case "meta":
      return (
        <svg viewBox="0 0 24 24" fill="none" className={`${className} text-blue-600 dark:text-blue-400`} aria-hidden="true">
          <path
            d="M7.2 16.5c-2.3 0-3.7-2-3.7-4.5s1.4-4.5 3.7-4.5c2 0 3.3 1.7 4.8 4.5 1.5 2.8 2.8 4.5 4.8 4.5 2.3 0 3.7-2 3.7-4.5s-1.4-4.5-3.7-4.5c-2 0-3.3 1.7-4.8 4.5-1.5 2.8-2.8 4.5-4.8 4.5Z"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      );
    case "mistral":
      return (
        <svg viewBox="0 0 24 24" fill="none" className={`${className} text-amber-500`} aria-hidden="true">
          <path d="M4 5h4v4H4V5Zm12 0h4v4h-4V5ZM4 10h16v4H4v-4Zm0 5h4v4H4v-4Zm6 0h4v4h-4v-4Zm6 0h4v4h-4v-4Z" fill="currentColor" />
        </svg>
      );
    case "xai":
      return (
        <svg viewBox="0 0 24 24" fill="none" className={`${className} text-slate-900 dark:text-slate-100`} aria-hidden="true">
          <path d="M5 4l14 16M19 4L5 20" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" />
        </svg>
      );
    case "tencent":
      return (
        <svg viewBox="0 0 24 24" fill="none" className={`${className} text-sky-600 dark:text-sky-400`} aria-hidden="true">
          <circle cx="12" cy="12" r="8.5" stroke="currentColor" strokeWidth="1.9" />
          <path d="M7.5 9.5h9M12 9.5V17" stroke="currentColor" strokeWidth="2.1" strokeLinecap="round" />
        </svg>
      );
    case "bytedance":
      return (
        <svg viewBox="0 0 24 24" fill="none" className={`${className} text-cyan-600 dark:text-cyan-400`} aria-hidden="true">
          <rect x="4" y="8" width="3" height="10" rx="1.2" fill="currentColor" />
          <rect x="9" y="11" width="3" height="7" rx="1.2" fill="currentColor" />
          <rect x="14" y="6" width="3" height="12" rx="1.2" fill="currentColor" />
          <rect x="19" y="9" width="3" height="9" rx="1.2" fill="currentColor" />
        </svg>
      );
    case "stepfun":
      return (
        <svg viewBox="0 0 24 24" fill="none" className={`${className} text-blue-500`} aria-hidden="true">
          <path d="M5 17h4v-4h4V9h6" stroke="currentColor" strokeWidth="2.3" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      );
    case "xiaomi":
      return (
        <svg viewBox="0 0 24 24" fill="none" className={`${className} text-orange-500`} aria-hidden="true">
          <rect x="3" y="4" width="18" height="16" rx="4" stroke="currentColor" strokeWidth="1.9" />
          <path d="M7.5 15V9h4a1.5 1.5 0 0 1 1.5 1.5V15m-3 0v-3.5M16.5 9v6" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" />
        </svg>
      );
    default:
      return (
        <svg viewBox="0 0 24 24" fill="none" className={`${className} text-slate-400 dark:text-slate-500`} aria-hidden="true">
          <circle cx="12" cy="12" r="8.5" stroke="currentColor" strokeWidth="1.8" strokeDasharray="3 2.5" />
          <circle cx="12" cy="12" r="2.2" fill="currentColor" />
        </svg>
      );
  }
}
