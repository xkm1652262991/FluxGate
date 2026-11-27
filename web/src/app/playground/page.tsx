"use client";

import { useEffect, useRef, useState } from "react";
import { AlertTriangle, BrainCircuit, Flame, Layers, Send, Sparkles, Square, Wrench } from "lucide-react";

import { AppShell } from "@/components/AppShell";
import {
  callEmbeddings,
  callRerank,
  getSavedPlaygroundKey,
  setSavedPlaygroundKey,
  streamChatCompletion,
} from "@/lib/api";
import { formatMicroQuota } from "@/lib/format";
import type { ChatMessage, EmbeddingResponse, RerankResponse, StreamTelemetry } from "@/lib/types";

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

export default function PlaygroundPage() {
  const [endpointMode, setEndpointMode] = useState<"chat" | "embeddings" | "rerank">("chat");
  const [apiKey, setApiKey] = useState("");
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
  const [ragLoading, setRagLoading] = useState(false);
  const [ragError, setRagError] = useState("");

  const abortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    setApiKey(getSavedPlaygroundKey());
  }, []);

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

  const handleRunEmbeddings = async () => {
    const inputs = embInput
      .split("\n")
      .map((s) => s.trim())
      .filter(Boolean);
    if (!apiKey.trim() || inputs.length === 0) return;
    setSavedPlaygroundKey(apiKey.trim());
    setRagLoading(true);
    setRagError("");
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
      setRagError(err instanceof Error ? err.message : "向量化调用失败");
    } finally {
      setRagLoading(false);
    }
  };

  const handleRunRerank = async () => {
    const docs = rerankDocs
      .split("\n")
      .map((s) => s.trim())
      .filter(Boolean);
    if (!apiKey.trim() || !rerankQuery.trim() || docs.length === 0) return;
    setSavedPlaygroundKey(apiKey.trim());
    setRagLoading(true);
    setRagError("");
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
      setRagError(err instanceof Error ? err.message : "重排序调用失败");
    } finally {
      setRagLoading(false);
    }
  };

  return (
    <AppShell>
      <div className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h1 className="text-2xl font-semibold tracking-tight text-white">多协议流式演练场</h1>
            <p className="text-sm text-slate-400">
              支持 Chat 对话 / Function Calling / 深度思考流、`/v1/embeddings` 向量化与 `/v1/rerank` 重排序实时调试
            </p>
          </div>
          {endpointMode === "chat" && (
            <button
              type="button"
              onClick={() => setShowChaos((s) => !s)}
              className={`inline-flex items-center gap-1.5 rounded-lg border px-3 py-1.5 text-xs font-medium ${
                showChaos
                  ? "border-amber-500/40 bg-amber-500/15 text-amber-200"
                  : "border-slate-700 bg-[#0f1624] text-slate-300"
              }`}
            >
              <Flame className="h-3.5 w-3.5" />
              故障注入演练 (Chaos)
            </button>
          )}
        </div>

        {/* Endpoint Mode Tabs */}
        <div className="inline-flex rounded-xl border border-slate-800 bg-[#0f1624] p-1 text-xs">
          <button
            type="button"
            onClick={() => setEndpointMode("chat")}
            className={`inline-flex items-center gap-1.5 rounded-lg px-3.5 py-1.5 font-medium transition ${
              endpointMode === "chat" ? "bg-indigo-600 text-white" : "text-slate-400 hover:text-slate-200"
            }`}
          >
            <Sparkles className="h-3.5 w-3.5" />
            Chat 对话 / Tool Calls
          </button>
          <button
            type="button"
            onClick={() => setEndpointMode("embeddings")}
            className={`inline-flex items-center gap-1.5 rounded-lg px-3.5 py-1.5 font-medium transition ${
              endpointMode === "embeddings" ? "bg-indigo-600 text-white" : "text-slate-400 hover:text-slate-200"
            }`}
          >
            <Layers className="h-3.5 w-3.5" />
            Embeddings 向量化
          </button>
          <button
            type="button"
            onClick={() => setEndpointMode("rerank")}
            className={`inline-flex items-center gap-1.5 rounded-lg px-3.5 py-1.5 font-medium transition ${
              endpointMode === "rerank" ? "bg-indigo-600 text-white" : "text-slate-400 hover:text-slate-200"
            }`}
          >
            <BrainCircuit className="h-3.5 w-3.5" />
            Rerank 重排序
          </button>
        </div>

        {/* Config Bar */}
        <div className="grid grid-cols-1 gap-3 rounded-xl border border-slate-800 bg-[#0f1624] p-3.5 md:grid-cols-12 text-xs">
          <div className={endpointMode === "chat" ? "md:col-span-4" : "md:col-span-12"}>
            <label className="mb-1 block text-slate-400">客户端 API 密钥 (sk-fg-...)</label>
            <input
              type="password"
              value={apiKey}
              onChange={(e) => setApiKey(e.target.value)}
              placeholder="粘贴 sk-fg-... 密钥，或前往大盘一键初始化"
              className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-1.5 font-mono text-slate-100"
            />
          </div>
          {endpointMode === "chat" && (
            <>
              <div className="md:col-span-3">
                <label className="mb-1 block text-slate-400">目标模型</label>
                <select
                  value={model}
                  onChange={(e) => setModel(e.target.value)}
                  className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-1.5 text-slate-100"
                >
                  <option value="gpt-4o">gpt-4o</option>
                  <option value="gpt-4o-mini">gpt-4o-mini</option>
                  <option value="deepseek-chat">deepseek-chat</option>
                  <option value="deepseek-reasoner">deepseek-reasoner (深度思考)</option>
                  <option value="claude-3-5-sonnet">claude-3-5-sonnet</option>
                </select>
              </div>
              <div className="md:col-span-1">
                <label className="mb-1 block text-slate-400">Max Tok</label>
                <input
                  type="number"
                  value={maxTokens}
                  onChange={(e) => setMaxTokens(Number(e.target.value))}
                  className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-2.5 py-1.5 text-slate-100"
                />
              </div>
              <div className="flex items-end md:col-span-2">
                <label className="flex w-full cursor-pointer items-center justify-center gap-1.5 rounded-lg border border-slate-700 bg-[#090d16] py-1.5 text-slate-200">
                  <input type="checkbox" checked={stream} onChange={(e) => setStream(e.target.checked)} />
                  SSE 流式
                </label>
              </div>
              <div className="flex items-end md:col-span-2">
                <label className="flex w-full cursor-pointer items-center justify-center gap-1.5 rounded-lg border border-indigo-500/30 bg-indigo-500/10 py-1.5 text-indigo-200">
                  <input type="checkbox" checked={enableTools} onChange={(e) => setEnableTools(e.target.checked)} />
                  挂载示例工具
                </label>
              </div>
            </>
          )}
        </div>

        {showChaos && endpointMode === "chat" && (
          <div className="grid grid-cols-1 gap-3 rounded-xl border border-amber-500/30 bg-amber-500/5 p-3.5 md:grid-cols-3 text-xs">
            <div>
              <label className="mb-1 block text-amber-200">模拟首字延迟 (X-Mock-TTFT-Ms)</label>
              <input
                value={mockTTFT}
                onChange={(e) => setMockTTFT(e.target.value)}
                placeholder="例如 500"
                className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-1.5 text-white"
              />
            </div>
            <div>
              <label className="mb-1 block text-amber-200">强制故障状态码 (X-Mock-Force-Status)</label>
              <select
                value={mockForceStatus}
                onChange={(e) => setMockForceStatus(e.target.value)}
                className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-1.5 text-white"
              >
                <option value="">无故障（健康）</option>
                <option value="429">429 上游限流（触发 L2 冷却与故障转移）</option>
                <option value="503">503 上游异常（触发故障转移）</option>
                <option value="401">401 上游鉴权失效（触发 L1 硬熔断）</option>
              </select>
            </div>
            <div>
              <label className="mb-1 block text-amber-200">模拟流式断线 (X-Mock-Drop-After-Chunks)</label>
              <input
                value={mockDropAfter}
                onChange={(e) => setMockDropAfter(e.target.value)}
                placeholder="例如 5（中途 EOF 断流）"
                className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-1.5 text-white"
              />
            </div>
          </div>
        )}

        <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
          {/* Left Main Panel */}
          <div className="lg:col-span-8">
            {endpointMode === "chat" && (
              <div className="flex h-[540px] flex-col rounded-xl border border-slate-800 bg-[#0f1624]">
                <div className="flex-1 space-y-3 overflow-y-auto p-4">
                  {messages.map((m, idx) => (
                    <div
                      key={idx}
                      className={`rounded-xl border px-3.5 py-2.5 text-sm leading-relaxed ${
                        m.role === "user"
                          ? "ml-10 border-indigo-500/30 bg-indigo-500/10 text-slate-100"
                          : m.role === "system"
                            ? "border-slate-800 bg-[#090d16] text-xs text-slate-400"
                            : "mr-10 border-slate-800 bg-[#0c121e] text-slate-200"
                      }`}
                    >
                      <div className="mb-1 text-[10px] font-semibold uppercase tracking-wider text-slate-500">
                        {ROLE_LABELS[m.role] || m.role}
                      </div>
                      {m.reasoning_content && (
                        <div className="mb-2 rounded-lg border border-sky-500/20 bg-sky-500/5 px-3 py-2 text-xs text-sky-200">
                          <div className="mb-1 flex items-center gap-1 font-semibold text-sky-300">
                            <BrainCircuit className="h-3.5 w-3.5" />
                            深度思考过程 (reasoning_content)
                          </div>
                          <div className="whitespace-pre-wrap">{m.reasoning_content}</div>
                        </div>
                      )}
                      {m.tool_calls && m.tool_calls.length > 0 && (
                        <div className="mb-2 rounded-lg border border-amber-500/25 bg-amber-500/10 px-3 py-2 text-xs text-amber-200">
                          <div className="mb-1 flex items-center gap-1 font-semibold text-amber-300">
                            <Wrench className="h-3.5 w-3.5" />
                            Function Calling 工具调用 (tool_calls)
                          </div>
                          {m.tool_calls.map((tc, tIdx) => (
                            <div key={tIdx} className="font-mono text-[11px] text-amber-100">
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

                <div className="border-t border-slate-800 p-3">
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
                      className="flex-1 resize-none rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-sm text-white outline-none focus:border-indigo-500"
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

            {endpointMode === "embeddings" && (
              <div className="space-y-4 rounded-xl border border-slate-800 bg-[#0f1624] p-4 text-xs">
                <div>
                  <label className="mb-1.5 block font-medium text-slate-300">
                    待向量化文本列表（每行一条，模型：`text-embedding-3-small`）
                  </label>
                  <textarea
                    rows={4}
                    value={embInput}
                    onChange={(e) => setEmbInput(e.target.value)}
                    className="w-full rounded-lg border border-slate-700 bg-[#090d16] p-3 text-sm text-white outline-none focus:border-indigo-500"
                  />
                </div>
                <div className="flex items-center justify-between">
                  {ragError ? <span className="text-rose-300">{ragError}</span> : <span />}
                  <button
                    type="button"
                    onClick={() => void handleRunEmbeddings()}
                    disabled={!apiKey.trim() || ragLoading}
                    className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500 disabled:opacity-40"
                  >
                    <Layers className="h-3.5 w-3.5" />
                    {ragLoading ? "计算中..." : "生成向量 (/v1/embeddings)"}
                  </button>
                </div>
                {embResult && (
                  <div className="space-y-2 rounded-xl border border-slate-800 bg-[#090d16] p-3.5">
                    <div className="font-semibold text-emerald-300">
                      返回 {embResult.data.length} 条向量 · Token 消耗：{embResult.usage?.total_tokens ?? 0}
                    </div>
                    {embResult.data.map((item) => {
                      const vec = Array.isArray(item.embedding) ? item.embedding : [];
                      return (
                        <div key={item.index} className="rounded border border-slate-800 bg-[#0c121e] p-2.5 font-mono text-[11px] text-slate-300">
                          <div>
                            #{item.index} · 维度 {vec.length}
                          </div>
                          <div className="mt-1 truncate text-slate-400">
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
              <div className="space-y-4 rounded-xl border border-slate-800 bg-[#0f1624] p-4 text-xs">
                <div className="grid grid-cols-1 gap-3 md:grid-cols-4">
                  <div className="md:col-span-3">
                    <label className="mb-1 block font-medium text-slate-300">检索 Query（模型：`bge-reranker-v2-m3`）</label>
                    <input
                      value={rerankQuery}
                      onChange={(e) => setRerankQuery(e.target.value)}
                      className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-sm text-white outline-none focus:border-indigo-500"
                    />
                  </div>
                  <div>
                    <label className="mb-1 block font-medium text-slate-300">Top N</label>
                    <input
                      type="number"
                      min={1}
                      value={rerankTopN}
                      onChange={(e) => setRerankTopN(Number(e.target.value))}
                      className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-sm text-white"
                    />
                  </div>
                </div>
                <div>
                  <label className="mb-1 block font-medium text-slate-300">候选文档列表（每行一条）</label>
                  <textarea
                    rows={4}
                    value={rerankDocs}
                    onChange={(e) => setRerankDocs(e.target.value)}
                    className="w-full rounded-lg border border-slate-700 bg-[#090d16] p-3 text-sm text-white outline-none focus:border-indigo-500"
                  />
                </div>
                <div className="flex items-center justify-between">
                  {ragError ? <span className="text-rose-300">{ragError}</span> : <span />}
                  <button
                    type="button"
                    onClick={() => void handleRunRerank()}
                    disabled={!apiKey.trim() || ragLoading}
                    className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500 disabled:opacity-40"
                  >
                    <BrainCircuit className="h-3.5 w-3.5" />
                    {ragLoading ? "重排中..." : "执行重排序 (/v1/rerank)"}
                  </button>
                </div>
                {rerankResult && (
                  <div className="space-y-2 rounded-xl border border-slate-800 bg-[#090d16] p-3.5">
                    <div className="font-semibold text-emerald-300">
                      重排序结果（按相关性降序）· Token：{rerankResult.usage?.total_tokens ?? 0}
                    </div>
                    {rerankResult.results.map((r) => (
                      <div key={r.index} className="space-y-1 rounded border border-slate-800 bg-[#0c121e] p-2.5">
                        <div className="flex items-center justify-between text-slate-200">
                          <span className="font-mono text-[11px] text-indigo-300">原文档 #{r.index}</span>
                          <span className="font-semibold text-emerald-300 tabular-nums">
                            Score: {r.relevance_score.toFixed(4)}
                          </span>
                        </div>
                        <div className="h-1.5 w-full overflow-hidden rounded-full bg-slate-800">
                          <div
                            className="h-full bg-indigo-500"
                            style={{ width: `${Math.min(100, Math.round(r.relevance_score * 100))}%` }}
                          />
                        </div>
                        <div className="text-slate-300">{typeof r.document === "string" ? r.document : JSON.stringify(r.document)}</div>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>

          {/* Telemetry Sidebar */}
          <div className="space-y-3 lg:col-span-4">
            <div className="rounded-xl border border-slate-800 bg-[#0f1624] p-4 text-xs">
              <div className="mb-2.5 flex items-center justify-between">
                <span className="font-semibold text-white">路由命中与容灾追踪</span>
                <span className="rounded bg-indigo-500/15 px-2 py-0.5 text-[11px] font-medium text-indigo-300">
                  {PHASE_LABELS[telemetry.phase] || telemetry.phase}
                </span>
              </div>
              <dl className="space-y-2 tabular-nums">
                <div className="flex justify-between">
                  <dt className="text-slate-400">请求 ID</dt>
                  <dd className="font-mono text-[11px] text-slate-200">
                    {telemetry.requestId ? `${telemetry.requestId.slice(0, 14)}...` : "-"}
                  </dd>
                </div>
                <div className="flex justify-between">
                  <dt className="text-slate-400">命中渠道</dt>
                  <dd className="font-medium text-white">
                    {telemetry.channelId ? `#${telemetry.channelId} (${telemetry.provider})` : "-"}
                  </dd>
                </div>
                <div className="flex justify-between">
                  <dt className="text-slate-400">容灾重试次数</dt>
                  <dd className={telemetry.retryCount > 0 ? "font-semibold text-amber-300" : "text-slate-200"}>
                    {telemetry.retryCount}
                  </dd>
                </div>
              </dl>
            </div>

            <div className="rounded-xl border border-slate-800 bg-[#0f1624] p-4 text-xs">
              <div className="mb-2.5 font-semibold text-white">流式延迟与 Token 计量</div>
              <dl className="space-y-2 tabular-nums">
                <div className="flex justify-between">
                  <dt className="text-slate-400">TTFT（首字延迟）</dt>
                  <dd className="font-semibold text-sky-300">{telemetry.ttftMs} ms</dd>
                </div>
                <div className="flex justify-between">
                  <dt className="text-slate-400">TPOT（逐字延迟）</dt>
                  <dd className="text-slate-200">{telemetry.tpotMs} ms/tok</dd>
                </div>
                <div className="flex justify-between">
                  <dt className="text-slate-400">端到端总耗时</dt>
                  <dd className="text-slate-200">{telemetry.totalElapsedMs} ms</dd>
                </div>
                <div className="flex justify-between border-t border-slate-800 pt-2">
                  <dt className="text-slate-400">Token（输入 + 输出 = 合计）</dt>
                  <dd className="font-medium text-white">
                    {telemetry.promptTokens} + {telemetry.completionTokens} = {telemetry.totalTokens}
                  </dd>
                </div>
              </dl>
            </div>

            <div className="rounded-xl border border-slate-800 bg-[#0f1624] p-4 text-xs">
              <div className="mb-2.5 font-semibold text-white">两阶段配额生命周期</div>
              <div className="space-y-2 tabular-nums">
                <div className="flex items-center justify-between rounded-lg bg-[#090d16] px-3 py-2">
                  <span className="text-slate-400">1. Lua 预冻结</span>
                  <span className="font-medium text-amber-300">{formatMicroQuota(telemetry.reservedQuota)}</span>
                </div>
                <div className="flex items-center justify-between rounded-lg bg-[#090d16] px-3 py-2">
                  <span className="text-slate-400">2. Lua 实时结算</span>
                  <span className="font-medium text-rose-300">
                    {telemetry.settledQuota > 0 ? `-${formatMicroQuota(telemetry.settledQuota)}` : "-"}
                  </span>
                </div>
                <div className="flex items-center justify-between rounded-lg bg-[#090d16] px-3 py-2">
                  <span className="text-slate-400">3. 余量退还</span>
                  <span className="font-medium text-emerald-300">
                    {telemetry.refundedQuota > 0 ? `+${formatMicroQuota(telemetry.refundedQuota)}` : "-"}
                  </span>
                </div>
              </div>
              {telemetry.errorMessage && (
                <div className="mt-3 flex items-start gap-2 rounded-lg border border-rose-500/30 bg-rose-500/10 p-2.5 text-rose-300">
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
