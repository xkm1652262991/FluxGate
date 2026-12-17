"use client";

import { useEffect, useRef, useState } from "react";
import {
  AlertTriangle,
  BrainCircuit,
  Flame,
  Image as ImageIcon,
  Layers,
  Mic,
  RefreshCw,
  Send,
  Sparkles,
  Square,
  Terminal,
  Upload,
  Volume2,
  Wrench,
} from "lucide-react";

import { AppShell } from "@/components/AppShell";
import {
  callAudioSpeech,
  callAudioTranscriptions,
  callEmbeddings,
  callImageGenerations,
  callRerank,
  fetchKeyModels,
  getSavedPlaygroundKey,
  setSavedPlaygroundKey,
  streamAnthropicMessages,
  streamChatCompletion,
} from "@/lib/api";
import { formatMicroQuota } from "@/lib/format";
import type {
  AudioTranscriptionResponse,
  ChatMessage,
  EmbeddingResponse,
  ImageGenerationResponse,
  RerankResponse,
  StreamTelemetry,
} from "@/lib/types";

type EndpointTab = "chat" | "anthropic" | "images" | "audio" | "embeddings" | "rerank";

const INITIAL_TELEMETRY: StreamTelemetry = {
  phase: "idle",
  requestId: "",
  channelId: 0,
  provider: "",
  retryCount: 0,
  ttftMs: 0,
  tpotMs: 0,
  totalElapsedMs: 0,
  promptTokens: 0,
  completionTokens: 0,
  totalTokens: 0,
  reservedQuota: 0,
  settledQuota: 0,
  refundedQuota: 0,
};

const PHASE_LABELS: Record<string, string> = {
  idle: "空闲",
  reserving: "预扣中",
  streaming: "流式输出中",
  settled: "已结算",
  aborted: "已中断",
  error: "异常",
};

const ROLE_LABELS: Record<string, string> = {
  system: "系统提示词",
  user: "用户",
  assistant: "模型助手",
  tool: "工具返回",
};

const SAMPLE_TOOLS = [
  {
    type: "function",
    function: {
      name: "query_gateway_metrics",
      description: "查询 FluxGate 网关当前 P95 TTFT 与上游渠道健康状态",
      parameters: {
        type: "object",
        properties: {
          service: { type: "string", description: "目标服务名" },
          window_minutes: { type: "integer", description: "时间窗口(分钟)" },
        },
        required: ["service"],
      },
    },
  },
];

const DEFAULT_CHAT_MODELS = [
  "gpt-4o",
  "gpt-4o-mini",
  "deepseek-chat",
  "deepseek-reasoner",
  "claude-3-5-sonnet",
];

const DEFAULT_ANTHROPIC_MODELS = [
  "claude-3-5-sonnet",
  "gpt-4o",
  "deepseek-reasoner",
];

export default function PlaygroundPage() {
  const [endpointMode, setEndpointMode] = useState<EndpointTab>("chat");
  const [apiKey, setApiKey] = useState("");
  const [keyModels, setKeyModels] = useState<string[] | null>(null);
  const [loadingModels, setLoadingModels] = useState(false);
  const [modelsError, setModelsError] = useState("");
  const [modelsReloadTick, setModelsReloadTick] = useState(0);
  const [model, setModel] = useState("gpt-4o");
  const [stream, setStream] = useState(true);
  const [maxTokens, setMaxTokens] = useState(256);
  const [enableTools, setEnableTools] = useState(false);

  const [messages, setMessages] = useState<ChatMessage[]>([
    { role: "system", content: "你是 FluxGate 企业级大模型网关工程助手，请用简明清晰的中文回答。" },
  ]);
  const [prompt, setPrompt] = useState("请解释 FluxGate 的两阶段预冻结结算（Reserve-Settle）配额模型是如何防止高并发超卖的？");
  const [streaming, setStreaming] = useState(false);
  const [telemetry, setTelemetry] = useState<StreamTelemetry>(INITIAL_TELEMETRY);

  // Anthropic native /v1/messages state
  const [anthModel, setAnthModel] = useState("claude-3-5-sonnet");
  const [anthSystem, setAnthSystem] = useState("你是 Claude Code CLI 背后接入的 FluxGate 企业网关架构顾问，请用中文精炼作答。");
  const [anthPrompt, setAnthPrompt] = useState("请验证通过 x-api-key 请求原生 /v1/messages 接口并返回标准 Anthropic SSE 事件流。");
  const [anthMessages, setAnthMessages] = useState<Array<{ role: "user" | "assistant"; content: string; thinking?: string }>>([]);

  // Image generation state
  const [imgModel, setImgModel] = useState("dall-e-3");
  const [imgPrompt, setImgPrompt] = useState("赛博朋克风格的企业级 AI 算力路由中枢架构图，深蓝与霓虹青色调");
  const [imgSize, setImgSize] = useState("1024x1024");
  const [imgQuality, setImgQuality] = useState("standard");
  const [imgN, setImgN] = useState(1);
  const [imgResult, setImgResult] = useState<ImageGenerationResponse | null>(null);

  // Audio TTS & STT state
  const [ttsModel, setTtsModel] = useState("tts-1");
  const [ttsVoice, setTtsVoice] = useState("alloy");
  const [ttsInput, setTtsInput] = useState("欢迎使用 FluxGate 企业级大模型统一多模态网关，语音合成与实时计费验证通过。");
  const [ttsAudioUrl, setTtsAudioUrl] = useState("");
  const [ttsBlob, setTtsBlob] = useState<Blob | null>(null);
  const [sttModel, setSttModel] = useState("whisper-1");
  const [sttFile, setSttFile] = useState<File | null>(null);
  const [sttResult, setSttResult] = useState<AudioTranscriptionResponse | null>(null);

  // Chaos injection options for testing mock-upstream
  const [showChaos, setShowChaos] = useState(false);
  const [mockTTFT, setMockTTFT] = useState("");
  const [mockForceStatus, setMockForceStatus] = useState("");
  const [mockDropAfter, setMockDropAfter] = useState("");

  // Embeddings state
  const [embInput, setEmbInput] = useState(
    "FluxGate 支持 Redis + Lua 两阶段配额预冻结防止高并发超卖。\nApache Kafka 按租户 ID 哈希分区保障计费事件严格有序。",
  );
  const [embResult, setEmbResult] = useState<EmbeddingResponse | null>(null);

  // Rerank state
  const [rerankQuery, setRerankQuery] = useState("两阶段配额防超卖");
  const [rerankDocs, setRerankDocs] = useState(
    "单节点 Flask 代理直接用 HTTP 转发没有限流功能。\nFluxGate 基于 Redis Lua 脚本实现 Reserve 冻结与 Settle 结算，彻底杜绝两阶段配额防超卖竞态。\nNginx 反向代理擅长静态资源缓存与七层负载分发。",
  );
  const [rerankTopN, setRerankTopN] = useState(3);
  const [rerankResult, setRerankResult] = useState<RerankResponse | null>(null);
  const [actionLoading, setActionLoading] = useState(false);
  const [actionError, setActionError] = useState("");

  const abortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    setApiKey(getSavedPlaygroundKey());
  }, []);

  useEffect(() => {
    const trimmed = apiKey.trim();
    if (!trimmed) {
      setKeyModels(null);
      setModelsError("");
      setLoadingModels(false);
      return;
    }

    const ac = new AbortController();
    const timer = setTimeout(async () => {
      setLoadingModels(true);
      setModelsError("");
      try {
        const list = await fetchKeyModels(trimmed, ac.signal);
        if (ac.signal.aborted) return;
        setKeyModels(list);
        if (list.length > 0) {
          setModel((prev) => (list.includes(prev) ? prev : list[0]));
          setAnthModel((prev) => {
            if (list.includes(prev)) return prev;
            const preferred = list.find((m) => m.toLowerCase().includes("claude"));
            return preferred || list[0];
          });
        }
      } catch (err) {
        if (ac.signal.aborted) return;
        setKeyModels(null);
        setModelsError(err instanceof Error ? err.message : "拉取模型列表失败");
      } finally {
        if (!ac.signal.aborted) {
          setLoadingModels(false);
        }
      }
    }, 250);

    return () => {
      clearTimeout(timer);
      ac.abort();
    };
  }, [apiKey, modelsReloadTick]);

  const chatModelOptions = keyModels !== null ? keyModels : DEFAULT_CHAT_MODELS;
  const anthModelOptions = keyModels !== null ? keyModels : DEFAULT_ANTHROPIC_MODELS;

  useEffect(() => {
    return () => {
      if (ttsAudioUrl) URL.revokeObjectURL(ttsAudioUrl);
    };
  }, [ttsAudioUrl]);

  const handleSendChat = async () => {
    if (!prompt.trim() || !apiKey.trim() || streaming) return;
    setSavedPlaygroundKey(apiKey.trim());

    const nextMessages: ChatMessage[] = [
      ...messages,
      { role: "user", content: prompt.trim() },
      { role: "assistant", content: "" },
    ];
    setMessages(nextMessages);
    setPrompt("");
    setStreaming(true);

    const ac = new AbortController();
    abortRef.current = ac;

    const mockHeaders: Record<string, string> = {};
    if (mockTTFT.trim()) mockHeaders["X-Mock-TTFT-Ms"] = mockTTFT.trim();
    if (mockForceStatus.trim()) mockHeaders["X-Mock-Force-Status"] = mockForceStatus.trim();
    if (mockDropAfter.trim()) mockHeaders["X-Mock-Drop-After-Chunks"] = mockDropAfter.trim();

    try {
      await streamChatCompletion({
        apiKey,
        model,
        messages: nextMessages.slice(0, -1),
        stream,
        maxTokens,
        tools: enableTools ? SAMPLE_TOOLS : undefined,
        mockHeaders,
        signal: ac.signal,
        onDelta: (delta) => {
          setMessages((prev) => {
            const copy = [...prev];
            const last = copy[copy.length - 1];
            copy[copy.length - 1] = { ...last, content: last.content + delta };
            return copy;
          });
        },
        onReasoningDelta: (rDelta) => {
          setMessages((prev) => {
            const copy = [...prev];
            const last = copy[copy.length - 1];
            copy[copy.length - 1] = {
              ...last,
              reasoning_content: (last.reasoning_content || "") + rDelta,
            };
            return copy;
          });
        },
        onToolCalls: (toolCalls) => {
          setMessages((prev) => {
            const copy = [...prev];
            const last = copy[copy.length - 1];
            copy[copy.length - 1] = { ...last, tool_calls: toolCalls };
            return copy;
          });
        },
        onTelemetry: (t) => setTelemetry(t),
      });
    } catch (err) {
      if (ac.signal.aborted) {
        setTelemetry((t) => ({ ...t, phase: "aborted" }));
      } else {
        const msg = err instanceof Error ? err.message : "请求失败";
        setMessages((prev) => {
          const copy = [...prev];
          copy[copy.length - 1] = { role: "assistant", content: `[请求异常] ${msg}` };
          return copy;
        });
      }
    } finally {
      abortRef.current = null;
      setStreaming(false);
    }
  };

  const handleSendAnthropic = async () => {
    if (!anthPrompt.trim() || !apiKey.trim() || streaming) return;
    setSavedPlaygroundKey(apiKey.trim());

    const nextHistory = [
      ...anthMessages.map((m) => ({ role: m.role, content: m.content })),
      { role: "user" as const, content: anthPrompt.trim() },
    ];
    setAnthMessages([...anthMessages, { role: "user", content: anthPrompt.trim() }, { role: "assistant", content: "" }]);
    setAnthPrompt("");
    setStreaming(true);

    const ac = new AbortController();
    abortRef.current = ac;

    try {
      await streamAnthropicMessages({
        apiKey,
        model: anthModel,
        system: anthSystem,
        messages: nextHistory,
        stream,
        maxTokens,
        signal: ac.signal,
        onDelta: (delta) => {
          setAnthMessages((prev) => {
            const copy = [...prev];
            const last = copy[copy.length - 1];
            copy[copy.length - 1] = { ...last, content: last.content + delta };
            return copy;
          });
        },
        onReasoningDelta: (rDelta) => {
          setAnthMessages((prev) => {
            const copy = [...prev];
            const last = copy[copy.length - 1];
            copy[copy.length - 1] = { ...last, thinking: (last.thinking || "") + rDelta };
            return copy;
          });
        },
        onTelemetry: (t) => setTelemetry(t),
      });
    } catch (err) {
      if (ac.signal.aborted) {
        setTelemetry((t) => ({ ...t, phase: "aborted" }));
      } else {
        const msg = err instanceof Error ? err.message : "请求失败";
        setAnthMessages((prev) => {
          const copy = [...prev];
          copy[copy.length - 1] = { role: "assistant", content: `[Anthropic 请求异常] ${msg}` };
          return copy;
        });
      }
    } finally {
      abortRef.current = null;
      setStreaming(false);
    }
  };

  const handleGenerateImages = async () => {
    if (!apiKey.trim() || !imgPrompt.trim()) return;
    setSavedPlaygroundKey(apiKey.trim());
    setActionLoading(true);
    setActionError("");
    try {
      const res = await callImageGenerations({
        apiKey,
        model: imgModel,
        prompt: imgPrompt.trim(),
        n: imgN,
        size: imgSize,
        quality: imgQuality,
      });
      setImgResult(res.data);
      setTelemetry({
        ...INITIAL_TELEMETRY,
        phase: "settled",
        requestId: res.requestId,
        channelId: res.channelId,
        provider: res.provider,
        ttftMs: res.ttftMs,
        totalElapsedMs: res.ttftMs,
        completionTokens: res.data.data.length,
        reservedQuota: res.reservedQuota,
        settledQuota: res.reservedQuota,
      });
    } catch (err) {
      setActionError(err instanceof Error ? err.message : "文生图调用失败");
    } finally {
      setActionLoading(false);
    }
  };

  const handleRunTTS = async () => {
    if (!apiKey.trim() || !ttsInput.trim()) return;
    setSavedPlaygroundKey(apiKey.trim());
    setActionLoading(true);
    setActionError("");
    try {
      const res = await callAudioSpeech({
        apiKey,
        model: ttsModel,
        input: ttsInput.trim(),
        voice: ttsVoice,
      });
      if (ttsAudioUrl) URL.revokeObjectURL(ttsAudioUrl);
      const nextUrl = URL.createObjectURL(res.blob);
      setTtsAudioUrl(nextUrl);
      setTtsBlob(res.blob);
      setTelemetry({
        ...INITIAL_TELEMETRY,
        phase: "settled",
        requestId: res.requestId,
        channelId: res.channelId,
        provider: res.provider,
        ttftMs: res.ttftMs,
        totalElapsedMs: res.ttftMs,
        promptTokens: ttsInput.trim().length,
        reservedQuota: res.reservedQuota,
        settledQuota: res.reservedQuota,
      });
    } catch (err) {
      setActionError(err instanceof Error ? err.message : "语音合成调用失败");
    } finally {
      setActionLoading(false);
    }
  };

  const handleRunSTT = async (sourceBlob?: Blob, sourceFilename?: string) => {
    const targetBlob = sourceBlob || sttFile || ttsBlob;
    const targetName = sourceFilename || sttFile?.name || "tts-synthesized.wav";
    if (!apiKey.trim() || !targetBlob) {
      setActionError("请先上传音频文件或先执行左侧 TTS 合成音频");
      return;
    }
    setSavedPlaygroundKey(apiKey.trim());
    setActionLoading(true);
    setActionError("");
    try {
      const res = await callAudioTranscriptions({
        apiKey,
        model: sttModel,
        file: targetBlob,
        filename: targetName,
      });
      setSttResult(res.data);
      setTelemetry({
        ...INITIAL_TELEMETRY,
        phase: "settled",
        requestId: res.requestId,
        channelId: res.channelId,
        provider: res.provider,
        ttftMs: res.ttftMs,
        totalElapsedMs: res.ttftMs,
        promptTokens: Math.ceil(res.data.duration || 1),
        reservedQuota: res.reservedQuota,
      });
    } catch (err) {
      setActionError(err instanceof Error ? err.message : "语音识别转写失败");
    } finally {
      setActionLoading(false);
    }
  };

  const handleRunEmbeddings = async () => {
    const inputs = embInput
      .split("\n")
      .map((s) => s.trim())
      .filter(Boolean);
    if (!apiKey.trim() || inputs.length === 0) return;
    setSavedPlaygroundKey(apiKey.trim());
    setActionLoading(true);
    setActionError("");
    try {
      const res = await callEmbeddings({ apiKey, model: "text-embedding-3-small", input: inputs });
      setEmbResult(res.data);
      setTelemetry({
        ...INITIAL_TELEMETRY,
        phase: "settled",
        requestId: res.requestId,
        channelId: res.channelId,
        provider: res.provider,
        ttftMs: res.ttftMs,
        totalElapsedMs: res.ttftMs,
        promptTokens: res.data.usage?.prompt_tokens || 0,
        totalTokens: res.data.usage?.total_tokens || 0,
        reservedQuota: res.reservedQuota,
      });
    } catch (err) {
      setActionError(err instanceof Error ? err.message : "向量化调用失败");
    } finally {
      setActionLoading(false);
    }
  };

  const handleRunRerank = async () => {
    const docs = rerankDocs
      .split("\n")
      .map((s) => s.trim())
      .filter(Boolean);
    if (!apiKey.trim() || !rerankQuery.trim() || docs.length === 0) return;
    setSavedPlaygroundKey(apiKey.trim());
    setActionLoading(true);
    setActionError("");
    try {
      const res = await callRerank({
        apiKey,
        model: "bge-reranker-v2-m3",
        query: rerankQuery.trim(),
        documents: docs,
        topN: rerankTopN,
      });
      setRerankResult(res.data);
      setTelemetry({
        ...INITIAL_TELEMETRY,
        phase: "settled",
        requestId: res.requestId,
        channelId: res.channelId,
        provider: res.provider,
        ttftMs: res.ttftMs,
        totalElapsedMs: res.ttftMs,
        promptTokens: res.data.usage?.prompt_tokens || 0,
        totalTokens: res.data.usage?.total_tokens || 0,
        reservedQuota: res.reservedQuota,
      });
    } catch (err) {
      setActionError(err instanceof Error ? err.message : "重排序调用失败");
    } finally {
      setActionLoading(false);
    }
  };

  const switchTab = (tab: EndpointTab) => {
    setActionError("");
    setEndpointMode(tab);
  };

  const selectCls =
    "w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-1.5 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100";

  return (
    <AppShell>
      <div className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h1 className="text-2xl font-semibold tracking-tight text-slate-900 dark:text-white">多协议与多模态演练场</h1>
            <p className="text-sm text-slate-500 dark:text-slate-400">
              全面覆盖 OpenAI Chat、Claude 原生 <code className="font-mono text-slate-700 dark:text-slate-300">/v1/messages</code>（x-api-key）、文生图、TTS/STT 语音、Embeddings 与 Rerank
            </p>
          </div>
          {endpointMode === "chat" && (
            <button
              type="button"
              onClick={() => setShowChaos((s) => !s)}
              className={`inline-flex items-center gap-1.5 rounded-lg border px-3 py-1.5 text-xs font-medium ${
                showChaos
                  ? "border-amber-300 bg-amber-50 text-amber-800 dark:border-amber-500/40 dark:bg-amber-500/15 dark:text-amber-200"
                  : "border-slate-200 bg-white text-slate-700 hover:bg-slate-50 dark:border-slate-700 dark:bg-[#0f1624] dark:text-slate-300"
              }`}
            >
              <Flame className="h-3.5 w-3.5" />
              故障注入演练 (Chaos)
            </button>
          )}
        </div>

        {/* Endpoint Mode Tabs */}
        <div className="flex flex-wrap gap-1 rounded-xl border border-slate-200 bg-white p-1 text-xs shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
          {[
            { id: "chat" as EndpointTab, icon: Sparkles, label: "Chat 对话" },
            { id: "anthropic" as EndpointTab, icon: Terminal, label: "Claude 原生 (/v1/messages)" },
            { id: "images" as EndpointTab, icon: ImageIcon, label: "文生图 (Images)" },
            { id: "audio" as EndpointTab, icon: Volume2, label: "语音合成 / 识别 (Audio)" },
            { id: "embeddings" as EndpointTab, icon: Layers, label: "Embeddings" },
            { id: "rerank" as EndpointTab, icon: BrainCircuit, label: "Rerank" },
          ].map((item) => {
            const Icon = item.icon;
            return (
              <button
                key={item.id}
                type="button"
                onClick={() => switchTab(item.id)}
                className={`inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 font-medium transition ${
                  endpointMode === item.id
                    ? "bg-indigo-600 text-white shadow-sm"
                    : "text-slate-600 hover:bg-slate-100 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-transparent dark:hover:text-slate-200"
                }`}
              >
                <Icon className="h-3.5 w-3.5" />
                {item.label}
              </button>
            );
          })}
        </div>

        {/* Config Bar */}
        <div className="grid grid-cols-1 gap-3 rounded-xl border border-slate-200 bg-white p-3.5 text-xs shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none md:grid-cols-12">
          <div className={endpointMode === "chat" || endpointMode === "anthropic" ? "md:col-span-4" : "md:col-span-12"}>
            <label className="mb-1 block text-slate-600 dark:text-slate-400">
              客户端 API 密钥 (sk-fg-...){endpointMode === "anthropic" ? " · 使用 x-api-key 请求头" : ""}
            </label>
            <input
              type="password"
              value={apiKey}
              onChange={(e) => setApiKey(e.target.value)}
              placeholder="粘贴 sk-fg-... 密钥，或前往大盘一键初始化"
              className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-1.5 font-mono text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
            />
          </div>
          {endpointMode === "chat" && (
            <>
              <div className="md:col-span-3">
                <div className="mb-1 flex items-center justify-between gap-2">
                  <label className="text-slate-600 dark:text-slate-400">
                    目标模型
                    {keyModels !== null && (
                      <span className="ml-1.5 text-[10px] text-emerald-600 dark:text-emerald-400">
                        (Key 已授权 {keyModels.length} 个)
                      </span>
                    )}
                  </label>
                  {apiKey.trim() && (
                    <button
                      type="button"
                      disabled={loadingModels}
                      onClick={() => setModelsReloadTick((t) => t + 1)}
                      title="按当前 Key 重新拉取 /v1/models"
                      className="inline-flex items-center gap-1 text-[10px] font-medium text-indigo-600 hover:underline disabled:opacity-50 dark:text-indigo-400"
                    >
                      <RefreshCw className={`h-3 w-3 ${loadingModels ? "animate-spin" : ""}`} />
                      {loadingModels ? "拉取中" : "同步模型"}
                    </button>
                  )}
                </div>
                <select
                  value={chatModelOptions.includes(model) ? model : chatModelOptions[0] || ""}
                  onChange={(e) => setModel(e.target.value)}
                  disabled={chatModelOptions.length === 0}
                  className={`${selectCls} font-mono`}
                >
                  {chatModelOptions.length === 0 ? (
                    <option value="">当前 Key 无可用模型</option>
                  ) : (
                    chatModelOptions.map((m) => (
                      <option key={m} value={m}>
                        {m}
                      </option>
                    ))
                  )}
                </select>
                {modelsError && (
                  <p className="mt-1 text-[10px] text-rose-500 dark:text-rose-400" title={modelsError}>
                    拉取 Key 模型失败：{modelsError}
                  </p>
                )}
              </div>
              <div className="md:col-span-1">
                <label className="mb-1 block text-slate-600 dark:text-slate-400">Max Tok</label>
                <input
                  type="number"
                  value={maxTokens}
                  onChange={(e) => setMaxTokens(Number(e.target.value))}
                  className="w-full rounded-lg border border-slate-300 bg-slate-50 px-2.5 py-1.5 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                />
              </div>
              <div className="flex items-end md:col-span-2">
                <label className="flex w-full cursor-pointer items-center justify-center gap-1.5 rounded-lg border border-slate-300 bg-slate-50 py-1.5 text-slate-700 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-200">
                  <input type="checkbox" checked={stream} onChange={(e) => setStream(e.target.checked)} />
                  SSE 流式
                </label>
              </div>
              <div className="flex items-end md:col-span-2">
                <label className="flex w-full cursor-pointer items-center justify-center gap-1.5 rounded-lg border border-indigo-200 bg-indigo-50 py-1.5 text-indigo-700 dark:border-indigo-500/30 dark:bg-indigo-500/10 dark:text-indigo-200">
                  <input type="checkbox" checked={enableTools} onChange={(e) => setEnableTools(e.target.checked)} />
                  挂载示例工具
                </label>
              </div>
            </>
          )}
          {endpointMode === "anthropic" && (
            <>
              <div className="md:col-span-4">
                <div className="mb-1 flex items-center justify-between gap-2">
                  <label className="text-slate-600 dark:text-slate-400">
                    Anthropic 入站目标模型
                    {keyModels !== null && (
                      <span className="ml-1.5 text-[10px] text-emerald-600 dark:text-emerald-400">
                        (Key 已授权 {keyModels.length} 个)
                      </span>
                    )}
                  </label>
                  {apiKey.trim() && (
                    <button
                      type="button"
                      disabled={loadingModels}
                      onClick={() => setModelsReloadTick((t) => t + 1)}
                      title="按当前 Key 重新拉取 /v1/models"
                      className="inline-flex items-center gap-1 text-[10px] font-medium text-indigo-600 hover:underline disabled:opacity-50 dark:text-indigo-400"
                    >
                      <RefreshCw className={`h-3 w-3 ${loadingModels ? "animate-spin" : ""}`} />
                      {loadingModels ? "拉取中" : "同步模型"}
                    </button>
                  )}
                </div>
                <select
                  value={anthModelOptions.includes(anthModel) ? anthModel : anthModelOptions[0] || ""}
                  onChange={(e) => setAnthModel(e.target.value)}
                  disabled={anthModelOptions.length === 0}
                  className={`${selectCls} font-mono`}
                >
                  {anthModelOptions.length === 0 ? (
                    <option value="">当前 Key 无可用模型</option>
                  ) : (
                    anthModelOptions.map((m) => (
                      <option key={m} value={m}>
                        {m}
                      </option>
                    ))
                  )}
                </select>
                {modelsError && (
                  <p className="mt-1 text-[10px] text-rose-500 dark:text-rose-400" title={modelsError}>
                    拉取 Key 模型失败：{modelsError}
                  </p>
                )}
              </div>
              <div className="md:col-span-2">
                <label className="mb-1 block text-slate-600 dark:text-slate-400">Max Tokens</label>
                <input
                  type="number"
                  value={maxTokens}
                  onChange={(e) => setMaxTokens(Number(e.target.value))}
                  className="w-full rounded-lg border border-slate-300 bg-slate-50 px-2.5 py-1.5 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                />
              </div>
              <div className="flex items-end md:col-span-2">
                <label className="flex w-full cursor-pointer items-center justify-center gap-1.5 rounded-lg border border-slate-300 bg-slate-50 py-1.5 text-slate-700 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-200">
                  <input type="checkbox" checked={stream} onChange={(e) => setStream(e.target.checked)} />
                  Anthropic SSE 流
                </label>
              </div>
            </>
          )}
        </div>

        {showChaos && endpointMode === "chat" && (
          <div className="grid grid-cols-1 gap-3 rounded-xl border border-amber-200 bg-amber-50/70 p-3.5 text-xs dark:border-amber-500/30 dark:bg-amber-500/5 md:grid-cols-3">
            <div>
              <label className="mb-1 block text-amber-800 dark:text-amber-200">模拟首字延迟 (X-Mock-TTFT-Ms)</label>
              <input
                value={mockTTFT}
                onChange={(e) => setMockTTFT(e.target.value)}
                placeholder="例如 500"
                className="w-full rounded-lg border border-amber-200 bg-white px-3 py-1.5 text-slate-900 dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
              />
            </div>
            <div>
              <label className="mb-1 block text-amber-800 dark:text-amber-200">强制故障状态码 (X-Mock-Force-Status)</label>
              <select
                value={mockForceStatus}
                onChange={(e) => setMockForceStatus(e.target.value)}
                className="w-full rounded-lg border border-amber-200 bg-white px-3 py-1.5 text-slate-900 dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
              >
                <option value="">无故障（健康）</option>
                <option value="429">429 上游限流（触发 L2 冷却与故障转移）</option>
                <option value="503">503 上游异常（触发故障转移）</option>
                <option value="401">401 上游鉴权失效（触发 L1 硬熔断）</option>
              </select>
            </div>
            <div>
              <label className="mb-1 block text-amber-800 dark:text-amber-200">模拟流式断线 (X-Mock-Drop-After-Chunks)</label>
              <input
                value={mockDropAfter}
                onChange={(e) => setMockDropAfter(e.target.value)}
                placeholder="例如 5（中途 EOF 断流）"
                className="w-full rounded-lg border border-amber-200 bg-white px-3 py-1.5 text-slate-900 dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
              />
            </div>
          </div>
        )}

        <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
          {/* Left Main Panel */}
          <div className="lg:col-span-8">
            {endpointMode === "chat" && (
              <div className="flex h-[540px] flex-col rounded-xl border border-slate-200 bg-white shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
                <div className="flex-1 space-y-3 overflow-y-auto p-4">
                  {messages.map((m, idx) => (
                    <div
                      key={idx}
                      className={`rounded-xl border px-3.5 py-2.5 text-sm leading-relaxed ${
                        m.role === "user"
                          ? "ml-10 border-indigo-200 bg-indigo-50 text-slate-900 dark:border-indigo-500/30 dark:bg-indigo-500/10 dark:text-slate-100"
                          : m.role === "system"
                            ? "border-slate-200 bg-slate-50 text-xs text-slate-500 dark:border-slate-800 dark:bg-[#090d16] dark:text-slate-400"
                            : "mr-10 border-slate-200 bg-slate-50/70 text-slate-800 dark:border-slate-800 dark:bg-[#0c121e] dark:text-slate-200"
                      }`}
                    >
                      <div className="mb-1 text-[10px] font-semibold uppercase tracking-wider text-slate-400 dark:text-slate-500">
                        {ROLE_LABELS[m.role] || m.role}
                      </div>
                      {m.reasoning_content && (
                        <div className="mb-2 rounded-lg border border-sky-200 bg-sky-50 px-3 py-2 text-xs text-sky-900 dark:border-sky-500/20 dark:bg-sky-500/5 dark:text-sky-200">
                          <div className="mb-1 flex items-center gap-1 font-semibold text-sky-700 dark:text-sky-300">
                            <BrainCircuit className="h-3.5 w-3.5" />
                            深度思考过程 (reasoning_content)
                          </div>
                          <div className="whitespace-pre-wrap">{m.reasoning_content}</div>
                        </div>
                      )}
                      {m.tool_calls && m.tool_calls.length > 0 && (
                        <div className="mb-2 rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-900 dark:border-amber-500/25 dark:bg-amber-500/10 dark:text-amber-200">
                          <div className="mb-1 flex items-center gap-1 font-semibold text-amber-700 dark:text-amber-300">
                            <Wrench className="h-3.5 w-3.5" />
                            Function Calling 工具调用 (tool_calls)
                          </div>
                          {m.tool_calls.map((tc, tIdx) => (
                            <div key={tIdx} className="font-mono text-[11px] text-amber-800 dark:text-amber-100">
                              {tc.function.name}({tc.function.arguments})
                            </div>
                          ))}
                        </div>
                      )}
                      {(m.content || (!m.tool_calls?.length && streaming && idx === messages.length - 1)) && (
                        <div className="whitespace-pre-wrap break-words">
                          {m.content || (streaming ? "..." : "")}
                        </div>
                      )}
                    </div>
                  ))}
                </div>

                <div className="border-t border-slate-200 p-3 dark:border-slate-800">
                  <div className="flex gap-2">
                    <textarea
                      rows={2}
                      value={prompt}
                      onChange={(e) => setPrompt(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" && !e.shiftKey) {
                          e.preventDefault();
                          void handleSendChat();
                        }
                      }}
                      placeholder="向 FluxGate 发送测试问题（Enter 发送，Shift+Enter 换行）..."
                      className="flex-1 resize-none rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-sm text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white dark:focus:bg-[#090d16]"
                    />
                    {streaming ? (
                      <button
                        type="button"
                        onClick={() => abortRef.current?.abort()}
                        className="inline-flex items-center gap-1.5 rounded-lg bg-rose-600 px-4 text-xs font-semibold text-white hover:bg-rose-500"
                      >
                        <Square className="h-3.5 w-3.5" />
                        停止
                      </button>
                    ) : (
                      <button
                        type="button"
                        onClick={() => void handleSendChat()}
                        disabled={!apiKey.trim()}
                        className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-4 text-xs font-semibold text-white hover:bg-indigo-500 disabled:opacity-40"
                      >
                        <Send className="h-3.5 w-3.5" />
                        发送
                      </button>
                    )}
                  </div>
                </div>
              </div>
            )}

            {endpointMode === "anthropic" && (
              <div className="flex h-[540px] flex-col rounded-xl border border-slate-200 bg-white shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
                <div className="border-b border-slate-200 bg-slate-50 p-3 text-xs dark:border-slate-800 dark:bg-[#090d16]">
                  <div className="mb-1 flex items-center justify-between text-slate-600 dark:text-slate-400">
                    <span>Anthropic System Prompt（支持 Claude Code CLI 原生接入格式）</span>
                    <span className="rounded bg-emerald-50 px-2 py-0.5 font-mono text-[10px] text-emerald-700 ring-1 ring-emerald-200 dark:bg-emerald-500/15 dark:text-emerald-300 dark:ring-0">
                      POST /v1/messages · Header: x-api-key
                    </span>
                  </div>
                  <input
                    value={anthSystem}
                    onChange={(e) => setAnthSystem(e.target.value)}
                    className="w-full rounded border border-slate-300 bg-white px-2.5 py-1.5 text-slate-800 outline-none focus:border-indigo-500 dark:border-slate-800 dark:bg-[#0c121e] dark:text-slate-200"
                  />
                </div>
                <div className="flex-1 space-y-3 overflow-y-auto p-4">
                  {anthMessages.length === 0 && (
                    <div className="rounded-xl border border-dashed border-slate-300 bg-slate-50/50 p-6 text-center text-xs text-slate-500 dark:border-slate-800 dark:bg-transparent">
                      本页直接通过 Anthropic 原生协议调用{" "}
                      <code className="font-mono text-slate-700 dark:text-slate-300">/v1/messages</code>，
                      既可直接命中 Claude 渠道，也可无缝容灾切换至 OpenAI/DeepSeek 渠道并实时反向输出标准{" "}
                      <code className="font-mono text-slate-700 dark:text-slate-300">message_start → content_block_delta → message_stop</code> 事件流。
                    </div>
                  )}
                  {anthMessages.map((m, idx) => (
                    <div
                      key={idx}
                      className={`rounded-xl border px-3.5 py-2.5 text-sm leading-relaxed ${
                        m.role === "user"
                          ? "ml-10 border-indigo-200 bg-indigo-50 text-slate-900 dark:border-indigo-500/30 dark:bg-indigo-500/10 dark:text-slate-100"
                          : "mr-10 border-slate-200 bg-slate-50/70 text-slate-800 dark:border-slate-800 dark:bg-[#0c121e] dark:text-slate-200"
                      }`}
                    >
                      <div className="mb-1 text-[10px] font-semibold uppercase tracking-wider text-slate-400 dark:text-slate-500">
                        {m.role === "user" ? "User (Anthropic Block)" : "Claude Assistant"}
                      </div>
                      {m.thinking && (
                        <div className="mb-2 rounded-lg border border-sky-200 bg-sky-50 px-3 py-2 text-xs text-sky-900 dark:border-sky-500/20 dark:bg-sky-500/5 dark:text-sky-200">
                          <div className="mb-1 font-semibold text-sky-700 dark:text-sky-300">Thinking Block (thinking_delta)</div>
                          <div className="whitespace-pre-wrap">{m.thinking}</div>
                        </div>
                      )}
                      <div className="whitespace-pre-wrap break-words">{m.content || (streaming ? "..." : "")}</div>
                    </div>
                  ))}
                </div>
                <div className="border-t border-slate-200 p-3 dark:border-slate-800">
                  <div className="flex gap-2">
                    <textarea
                      rows={2}
                      value={anthPrompt}
                      onChange={(e) => setAnthPrompt(e.target.value)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" && !e.shiftKey) {
                          e.preventDefault();
                          void handleSendAnthropic();
                        }
                      }}
                      placeholder="向原生 /v1/messages 端点发送消息..."
                      className="flex-1 resize-none rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-sm text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white dark:focus:bg-[#090d16]"
                    />
                    <button
                      type="button"
                      onClick={() => void handleSendAnthropic()}
                      disabled={!apiKey.trim() || streaming}
                      className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-4 text-xs font-semibold text-white hover:bg-indigo-500 disabled:opacity-40"
                    >
                      <Send className="h-3.5 w-3.5" />
                      发送 /v1/messages
                    </button>
                  </div>
                </div>
              </div>
            )}

            {endpointMode === "images" && (
              <div className="space-y-4 rounded-xl border border-slate-200 bg-white p-4 text-xs shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
                <div className="grid grid-cols-1 gap-3 md:grid-cols-4">
                  <div>
                    <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">绘图模型</label>
                    <select value={imgModel} onChange={(e) => setImgModel(e.target.value)} className={selectCls}>
                      <option value="dall-e-3">dall-e-3</option>
                      <option value="gpt-image-1">gpt-image-1</option>
                    </select>
                  </div>
                  <div>
                    <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">分辨率 Size</label>
                    <select value={imgSize} onChange={(e) => setImgSize(e.target.value)} className={selectCls}>
                      <option value="1024x1024">1024x1024 (1.0x)</option>
                      <option value="1024x1792">1024x1792 竖版 (1.5x)</option>
                      <option value="1792x1024">1792x1024 横版 (1.5x)</option>
                    </select>
                  </div>
                  <div>
                    <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">画质 Quality</label>
                    <select value={imgQuality} onChange={(e) => setImgQuality(e.target.value)} className={selectCls}>
                      <option value="standard">standard (1.0x)</option>
                      <option value="hd">hd 高清 (2.0x)</option>
                    </select>
                  </div>
                  <div>
                    <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">生成张数 (N)</label>
                    <select value={imgN} onChange={(e) => setImgN(Number(e.target.value))} className={selectCls}>
                      <option value={1}>1 张</option>
                      <option value={2}>2 张</option>
                      <option value={3}>3 张</option>
                      <option value={4}>4 张</option>
                    </select>
                  </div>
                </div>
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">视觉生成提示词 (Prompt)</label>
                  <textarea
                    rows={3}
                    value={imgPrompt}
                    onChange={(e) => setImgPrompt(e.target.value)}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 p-3 text-sm text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
                <div className="flex items-center justify-between gap-2">
                  {actionError ? (
                    <span className="text-rose-600 dark:text-rose-300">{actionError}</span>
                  ) : (
                    <span className="text-slate-500">按「张数 × 画质倍率 × 分辨率倍率 × 租户分组折扣」精确计量</span>
                  )}
                  <button
                    type="button"
                    onClick={() => void handleGenerateImages()}
                    disabled={!apiKey.trim() || actionLoading}
                    className="inline-flex shrink-0 items-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500 disabled:opacity-40"
                  >
                    <ImageIcon className="h-3.5 w-3.5" />
                    {actionLoading ? "生图中..." : "生成图片 (/v1/images/generations)"}
                  </button>
                </div>
                {imgResult && (
                  <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
                    {imgResult.data.map((item, i) => {
                      const src = item.url || (item.b64_json ? `data:image/png;base64,${item.b64_json}` : "");
                      return (
                        <div key={i} className="overflow-hidden rounded-xl border border-slate-200 bg-slate-50 dark:border-slate-800 dark:bg-[#090d16]">
                          {src && <img src={src} alt={`generated-${i}`} className="w-full object-cover" />}
                          {item.revised_prompt && (
                            <div className="p-2.5 text-[11px] text-slate-600 dark:text-slate-300">{item.revised_prompt}</div>
                          )}
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            )}

            {endpointMode === "audio" && (
              <div className="space-y-4 text-xs">
                {actionError && (
                  <div className="rounded-xl border border-rose-200 bg-rose-50 p-3 text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-200">
                    {actionError}
                  </div>
                )}
                <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
                  {/* TTS */}
                  <div className="space-y-3 rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
                    <div className="flex items-center gap-2 font-semibold text-slate-900 dark:text-white">
                      <Volume2 className="h-4 w-4 text-indigo-600 dark:text-indigo-400" />
                      语音合成 TTS (<code className="font-mono text-indigo-600 dark:text-indigo-300">/v1/audio/speech</code>)
                    </div>
                    <div className="grid grid-cols-2 gap-2">
                      <div>
                        <label className="mb-1 block text-slate-500 dark:text-slate-400">TTS 模型</label>
                        <select value={ttsModel} onChange={(e) => setTtsModel(e.target.value)} className={selectCls}>
                          <option value="tts-1">tts-1 (7,500 mq/1K字符)</option>
                          <option value="tts-1-hd">tts-1-hd (15,000 mq/1K字符)</option>
                        </select>
                      </div>
                      <div>
                        <label className="mb-1 block text-slate-500 dark:text-slate-400">音色 Voice</label>
                        <select value={ttsVoice} onChange={(e) => setTtsVoice(e.target.value)} className={selectCls}>
                          <option value="alloy">alloy</option>
                          <option value="nova">nova</option>
                          <option value="shimmer">shimmer</option>
                          <option value="echo">echo</option>
                        </select>
                      </div>
                    </div>
                    <div>
                      <label className="mb-1 block text-slate-500 dark:text-slate-400">待合成文本（当前 {ttsInput.length} 字符）</label>
                      <textarea
                        rows={4}
                        value={ttsInput}
                        onChange={(e) => setTtsInput(e.target.value)}
                        className="w-full rounded-lg border border-slate-300 bg-slate-50 p-2.5 text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-100"
                      />
                    </div>
                    <button
                      type="button"
                      onClick={() => void handleRunTTS()}
                      disabled={!apiKey.trim() || actionLoading}
                      className="w-full rounded-lg bg-indigo-600 py-2 font-semibold text-white hover:bg-indigo-500 disabled:opacity-40"
                    >
                      {actionLoading ? "合成音频流中..." : "合成二进制音频流"}
                    </button>
                    {ttsAudioUrl && (
                      <div className="space-y-2 rounded-lg border border-slate-200 bg-slate-50 p-3 dark:border-slate-800 dark:bg-[#090d16]">
                        <audio controls src={ttsAudioUrl} className="w-full" />
                        <button
                          type="button"
                          onClick={() => void handleRunSTT(ttsBlob || undefined, "tts-synthesized.wav")}
                          className="w-full rounded-lg border border-emerald-300 bg-emerald-50 py-1.5 font-medium text-emerald-700 hover:bg-emerald-100 dark:border-emerald-500/40 dark:bg-emerald-500/10 dark:text-emerald-200 dark:hover:bg-emerald-500/20"
                        >
                          一键将生成的音频送入 Whisper STT 验证闭环 →
                        </button>
                      </div>
                    )}
                  </div>

                  {/* STT */}
                  <div className="space-y-3 rounded-xl border border-slate-200 bg-white p-4 shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
                    <div className="flex items-center gap-2 font-semibold text-slate-900 dark:text-white">
                      <Mic className="h-4 w-4 text-sky-600 dark:text-sky-400" />
                      语音转文字 STT (<code className="font-mono text-sky-600 dark:text-sky-300">/v1/audio/transcriptions</code>)
                    </div>
                    <div>
                      <label className="mb-1 block text-slate-500 dark:text-slate-400">STT 识别模型</label>
                      <select value={sttModel} onChange={(e) => setSttModel(e.target.value)} className={selectCls}>
                        <option value="whisper-1">whisper-1 (50 mq/秒)</option>
                      </select>
                    </div>
                    <label className="flex cursor-pointer flex-col items-center justify-center gap-1.5 rounded-xl border border-dashed border-slate-300 bg-slate-50 p-5 text-slate-500 hover:border-indigo-400 hover:text-slate-700 dark:border-slate-700 dark:bg-[#090d16] dark:text-slate-400 dark:hover:border-indigo-500/60 dark:hover:text-slate-200">
                      <Upload className="h-5 w-5" />
                      <span>{sttFile ? `已选文件：${sttFile.name} (${sttFile.size} B)` : "点击选择本地 .wav / .mp3 音频文件（≤25MB）"}</span>
                      <input
                        type="file"
                        accept="audio/*"
                        className="hidden"
                        onChange={(e) => setSttFile(e.target.files?.[0] || null)}
                      />
                    </label>
                    <button
                      type="button"
                      onClick={() => void handleRunSTT()}
                      disabled={!apiKey.trim() || actionLoading || (!sttFile && !ttsBlob)}
                      className="w-full rounded-lg bg-sky-600 py-2 font-semibold text-white hover:bg-sky-500 disabled:opacity-40"
                    >
                      {actionLoading ? "上传转写中..." : "上传 Multipart 执行转写"}
                    </button>
                    {sttResult && (
                      <div className="space-y-1.5 rounded-lg border border-slate-200 bg-slate-50 p-3 dark:border-slate-800 dark:bg-[#090d16]">
                        <div className="flex items-center justify-between text-[11px] text-emerald-700 dark:text-emerald-300">
                          <span>转写文本结果</span>
                          <span className="font-mono">duration: {sttResult.duration ?? "-"}s</span>
                        </div>
                        <p className="leading-relaxed text-slate-800 dark:text-slate-100">{sttResult.text}</p>
                      </div>
                    )}
                  </div>
                </div>
              </div>
            )}

            {endpointMode === "embeddings" && (
              <div className="space-y-4 rounded-xl border border-slate-200 bg-white p-4 text-xs shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
                <div>
                  <label className="mb-1.5 block font-medium text-slate-700 dark:text-slate-300">
                    待向量化文本列表（每行一条，模型：`text-embedding-3-small`）
                  </label>
                  <textarea
                    rows={4}
                    value={embInput}
                    onChange={(e) => setEmbInput(e.target.value)}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 p-3 text-sm text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
                <div className="flex items-center justify-between">
                  {actionError ? <span className="text-rose-600 dark:text-rose-300">{actionError}</span> : <span />}
                  <button
                    type="button"
                    onClick={() => void handleRunEmbeddings()}
                    disabled={!apiKey.trim() || actionLoading}
                    className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500 disabled:opacity-40"
                  >
                    <Layers className="h-3.5 w-3.5" />
                    {actionLoading ? "计算中..." : "生成向量 (/v1/embeddings)"}
                  </button>
                </div>
                {embResult && (
                  <div className="space-y-2 rounded-xl border border-slate-200 bg-slate-50 p-3.5 dark:border-slate-800 dark:bg-[#090d16]">
                    <div className="font-semibold text-emerald-700 dark:text-emerald-300">
                      返回 {embResult.data.length} 条向量 · Token 消耗：{embResult.usage?.total_tokens ?? 0}
                    </div>
                    {embResult.data.map((item) => {
                      const vec = Array.isArray(item.embedding) ? item.embedding : [];
                      return (
                        <div key={item.index} className="rounded border border-slate-200 bg-white p-2.5 font-mono text-[11px] text-slate-700 dark:border-slate-800 dark:bg-[#0c121e] dark:text-slate-300">
                          <div>
                            #{item.index} · 维度 {vec.length}
                          </div>
                          <div className="mt-1 truncate text-slate-500 dark:text-slate-400">
                            [{vec.slice(0, 8).join(", ")} ...]
                          </div>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            )}

            {endpointMode === "rerank" && (
              <div className="space-y-4 rounded-xl border border-slate-200 bg-white p-4 text-xs shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
                <div className="grid grid-cols-1 gap-3 md:grid-cols-4">
                  <div className="md:col-span-3">
                    <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">检索 Query（模型：`bge-reranker-v2-m3`）</label>
                    <input
                      value={rerankQuery}
                      onChange={(e) => setRerankQuery(e.target.value)}
                      className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-sm text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                    />
                  </div>
                  <div>
                    <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">Top N</label>
                    <input
                      type="number"
                      min={1}
                      value={rerankTopN}
                      onChange={(e) => setRerankTopN(Number(e.target.value))}
                      className="w-full rounded-lg border border-slate-300 bg-slate-50 px-3 py-2 text-sm text-slate-900 dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                    />
                  </div>
                </div>
                <div>
                  <label className="mb-1 block font-medium text-slate-700 dark:text-slate-300">候选文档列表（每行一条）</label>
                  <textarea
                    rows={4}
                    value={rerankDocs}
                    onChange={(e) => setRerankDocs(e.target.value)}
                    className="w-full rounded-lg border border-slate-300 bg-slate-50 p-3 text-sm text-slate-900 outline-none focus:border-indigo-500 focus:bg-white dark:border-slate-700 dark:bg-[#090d16] dark:text-white"
                  />
                </div>
                <div className="flex items-center justify-between">
                  {actionError ? <span className="text-rose-600 dark:text-rose-300">{actionError}</span> : <span />}
                  <button
                    type="button"
                    onClick={() => void handleRunRerank()}
                    disabled={!apiKey.trim() || actionLoading}
                    className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500 disabled:opacity-40"
                  >
                    <BrainCircuit className="h-3.5 w-3.5" />
                    {actionLoading ? "重排中..." : "执行重排序 (/v1/rerank)"}
                  </button>
                </div>
                {rerankResult && (
                  <div className="space-y-2 rounded-xl border border-slate-200 bg-slate-50 p-3.5 dark:border-slate-800 dark:bg-[#090d16]">
                    <div className="font-semibold text-emerald-700 dark:text-emerald-300">
                      重排序结果（按相关性降序）· Token：{rerankResult.usage?.total_tokens ?? 0}
                    </div>
                    {rerankResult.results.map((r) => (
                      <div key={r.index} className="space-y-1 rounded border border-slate-200 bg-white p-2.5 dark:border-slate-800 dark:bg-[#0c121e]">
                        <div className="flex items-center justify-between text-slate-800 dark:text-slate-200">
                          <span className="font-mono text-[11px] text-indigo-600 dark:text-indigo-300">原文档 #{r.index}</span>
                          <span className="font-semibold text-emerald-600 tabular-nums dark:text-emerald-300">
                            Score: {r.relevance_score.toFixed(4)}
                          </span>
                        </div>
                        <div className="h-1.5 w-full overflow-hidden rounded-full bg-slate-200 dark:bg-slate-800">
                          <div
                            className="h-full bg-indigo-500"
                            style={{ width: `${Math.min(100, Math.round(r.relevance_score * 100))}%` }}
                          />
                        </div>
                        <div className="text-slate-700 dark:text-slate-300">{typeof r.document === "string" ? r.document : JSON.stringify(r.document)}</div>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>

          {/* Telemetry Sidebar */}
          <div className="space-y-3 lg:col-span-4">
            <div className="rounded-xl border border-slate-200 bg-white p-4 text-xs shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
              <div className="mb-2.5 flex items-center justify-between">
                <span className="font-semibold text-slate-900 dark:text-white">路由命中与容灾追踪</span>
                <span className="rounded bg-indigo-50 px-2 py-0.5 text-[11px] font-medium text-indigo-700 dark:bg-indigo-500/15 dark:text-indigo-300">
                  {PHASE_LABELS[telemetry.phase] || telemetry.phase}
                </span>
              </div>
              <dl className="space-y-2 tabular-nums">
                <div className="flex justify-between">
                  <dt className="text-slate-500 dark:text-slate-400">请求 ID</dt>
                  <dd className="font-mono text-[11px] text-slate-700 dark:text-slate-200">
                    {telemetry.requestId ? `${telemetry.requestId.slice(0, 14)}...` : "-"}
                  </dd>
                </div>
                <div className="flex justify-between">
                  <dt className="text-slate-500 dark:text-slate-400">命中渠道</dt>
                  <dd className="font-medium text-slate-900 dark:text-white">
                    {telemetry.channelId ? `#${telemetry.channelId} (${telemetry.provider})` : "-"}
                  </dd>
                </div>
                <div className="flex justify-between">
                  <dt className="text-slate-500 dark:text-slate-400">容灾重试次数</dt>
                  <dd className={telemetry.retryCount > 0 ? "font-semibold text-amber-600 dark:text-amber-300" : "text-slate-700 dark:text-slate-200"}>
                    {telemetry.retryCount}
                  </dd>
                </div>
              </dl>
            </div>

            <div className="rounded-xl border border-slate-200 bg-white p-4 text-xs shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
              <div className="mb-2.5 font-semibold text-slate-900 dark:text-white">延迟与计量单元</div>
              <dl className="space-y-2 tabular-nums">
                <div className="flex justify-between">
                  <dt className="text-slate-500 dark:text-slate-400">TTFT / 响应耗时</dt>
                  <dd className="font-semibold text-sky-600 dark:text-sky-300">{telemetry.ttftMs} ms</dd>
                </div>
                <div className="flex justify-between">
                  <dt className="text-slate-500 dark:text-slate-400">TPOT（逐字延迟）</dt>
                  <dd className="text-slate-700 dark:text-slate-200">{telemetry.tpotMs} ms/tok</dd>
                </div>
                <div className="flex justify-between">
                  <dt className="text-slate-500 dark:text-slate-400">端到端总耗时</dt>
                  <dd className="text-slate-700 dark:text-slate-200">{telemetry.totalElapsedMs} ms</dd>
                </div>
                <div className="flex justify-between border-t border-slate-200 pt-2 dark:border-slate-800">
                  <dt className="text-slate-500 dark:text-slate-400">输入 + 输出计量</dt>
                  <dd className="font-medium text-slate-900 dark:text-white">
                    {telemetry.promptTokens} + {telemetry.completionTokens} = {telemetry.totalTokens || telemetry.promptTokens + telemetry.completionTokens}
                  </dd>
                </div>
              </dl>
            </div>

            <div className="rounded-xl border border-slate-200 bg-white p-4 text-xs shadow-sm dark:border-slate-800 dark:bg-[#0f1624] dark:shadow-none">
              <div className="mb-2.5 font-semibold text-slate-900 dark:text-white">两阶段配额生命周期</div>
              <div className="space-y-2 tabular-nums">
                <div className="flex items-center justify-between rounded-lg border border-slate-200/70 bg-slate-50 px-3 py-2 dark:border-0 dark:bg-[#090d16]">
                  <span className="text-slate-600 dark:text-slate-400">1. Lua 预冻结</span>
                  <span className="font-medium text-amber-600 dark:text-amber-300">{formatMicroQuota(telemetry.reservedQuota)}</span>
                </div>
                <div className="flex items-center justify-between rounded-lg border border-slate-200/70 bg-slate-50 px-3 py-2 dark:border-0 dark:bg-[#090d16]">
                  <span className="text-slate-600 dark:text-slate-400">2. Lua 实时结算</span>
                  <span className="font-medium text-rose-600 dark:text-rose-300">
                    {telemetry.settledQuota > 0 ? `-${formatMicroQuota(telemetry.settledQuota)}` : "-"}
                  </span>
                </div>
                <div className="flex items-center justify-between rounded-lg border border-slate-200/70 bg-slate-50 px-3 py-2 dark:border-0 dark:bg-[#090d16]">
                  <span className="text-slate-600 dark:text-slate-400">3. 余量退还</span>
                  <span className="font-medium text-emerald-600 dark:text-emerald-300">
                    {telemetry.refundedQuota > 0 ? `+${formatMicroQuota(telemetry.refundedQuota)}` : "-"}
                  </span>
                </div>
              </div>
              {telemetry.errorMessage && (
                <div className="mt-3 flex items-start gap-2 rounded-lg border border-rose-200 bg-rose-50 p-2.5 text-rose-700 dark:border-rose-500/30 dark:bg-rose-500/10 dark:text-rose-300">
                  <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                  <span>{telemetry.errorMessage}</span>
                </div>
              )}
            </div>
          </div>
        </div>
      </div>
    </AppShell>
  );
}
