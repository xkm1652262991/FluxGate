"use client";

import { useEffect, useRef, useState } from "react";
import { AlertTriangle, Flame, Send, Square } from "lucide-react";

import { AppShell } from "@/components/AppShell";
import {
  getSavedPlaygroundKey,
  setSavedPlaygroundKey,
  streamChatCompletion,
} from "@/lib/api";
import { formatMicroQuota } from "@/lib/format";
import type { ChatMessage, StreamTelemetry } from "@/lib/types";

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

export default function PlaygroundPage() {
  const [apiKey, setApiKey] = useState("");
  const [model, setModel] = useState("gpt-4o");
  const [stream, setStream] = useState(true);
  const [maxTokens, setMaxTokens] = useState(256);
  const [messages, setMessages] = useState<ChatMessage[]>([
    { role: "system", content: "You are a concise FluxGate engineering assistant." },
  ]);
  const [prompt, setPrompt] = useState("Explain how FluxGate's Reserve-Settle quota model prevents overdrafts.");
  const [streaming, setStreaming] = useState(false);
  const [telemetry, setTelemetry] = useState<StreamTelemetry>(INITIAL_TELEMETRY);

  // Chaos injection options for testing mock-upstream
  const [showChaos, setShowChaos] = useState(false);
  const [mockTTFT, setMockTTFT] = useState("");
  const [mockForceStatus, setMockForceStatus] = useState("");
  const [mockDropAfter, setMockDropAfter] = useState("");

  const abortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    setApiKey(getSavedPlaygroundKey());
  }, []);

  const handleSend = async () => {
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
        onTelemetry: (t) => setTelemetry(t),
      });
    } catch (err) {
      if (ac.signal.aborted) {
        setTelemetry((t) => ({ ...t, phase: "aborted" }));
      } else {
        const msg = err instanceof Error ? err.message : "Request failed";
        setMessages((prev) => {
          const copy = [...prev];
          copy[copy.length - 1] = { role: "assistant", content: `[Error] ${msg}` };
          return copy;
        });
      }
    } finally {
      abortRef.current = null;
      setStreaming(false);
    }
  };

  return (
    <AppShell>
      <div className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h1 className="text-2xl font-semibold tracking-tight text-white">SSE Streaming Playground</h1>
            <p className="text-sm text-slate-400">
              Native Fetch ReadableStream inspector showing live TTFT, TPOT, Failover, and 2-Phase Reserve → Settle
            </p>
          </div>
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
            Chaos Headers
          </button>
        </div>

        {/* Config Bar */}
        <div className="grid grid-cols-1 gap-3 rounded-xl border border-slate-800 bg-[#0f1624] p-3.5 md:grid-cols-12 text-xs">
          <div className="md:col-span-5">
            <label className="mb-1 block text-slate-400">Client API Key (sk-fg-...)</label>
            <input
              type="password"
              value={apiKey}
              onChange={(e) => setApiKey(e.target.value)}
              placeholder="Paste raw sk-fg-... key or Bootstrap from Dashboard"
              className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-1.5 font-mono text-slate-100"
            />
          </div>
          <div className="md:col-span-3">
            <label className="mb-1 block text-slate-400">Model</label>
            <select
              value={model}
              onChange={(e) => setModel(e.target.value)}
              className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-1.5 text-slate-100"
            >
              <option value="gpt-4o">gpt-4o</option>
              <option value="gpt-4o-mini">gpt-4o-mini</option>
              <option value="deepseek-chat">deepseek-chat</option>
              <option value="claude-3-5-sonnet">claude-3-5-sonnet</option>
            </select>
          </div>
          <div className="md:col-span-2">
            <label className="mb-1 block text-slate-400">Max Tokens</label>
            <input
              type="number"
              value={maxTokens}
              onChange={(e) => setMaxTokens(Number(e.target.value))}
              className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-1.5 text-slate-100"
            />
          </div>
          <div className="flex items-end md:col-span-2">
            <label className="flex w-full cursor-pointer items-center justify-center gap-2 rounded-lg border border-slate-700 bg-[#090d16] py-1.5 text-slate-200">
              <input type="checkbox" checked={stream} onChange={(e) => setStream(e.target.checked)} />
              Stream SSE
            </label>
          </div>
        </div>

        {showChaos && (
          <div className="grid grid-cols-1 gap-3 rounded-xl border border-amber-500/30 bg-amber-500/5 p-3.5 md:grid-cols-3 text-xs">
            <div>
              <label className="mb-1 block text-amber-200">X-Mock-TTFT-Ms</label>
              <input
                value={mockTTFT}
                onChange={(e) => setMockTTFT(e.target.value)}
                placeholder="e.g. 500"
                className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-1.5 text-white"
              />
            </div>
            <div>
              <label className="mb-1 block text-amber-200">X-Mock-Force-Status</label>
              <select
                value={mockForceStatus}
                onChange={(e) => setMockForceStatus(e.target.value)}
                className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-1.5 text-white"
              >
                <option value="">None (Healthy)</option>
                <option value="429">429 Rate Limit (Triggers L2 + Failover)</option>
                <option value="503">503 Upstream Error (Triggers Failover)</option>
                <option value="401">401 Invalid Key (Triggers L1 Hard Trip)</option>
              </select>
            </div>
            <div>
              <label className="mb-1 block text-amber-200">X-Mock-Drop-After-Chunks</label>
              <input
                value={mockDropAfter}
                onChange={(e) => setMockDropAfter(e.target.value)}
                placeholder="e.g. 5 (Mid-stream EOF)"
                className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-1.5 text-white"
              />
            </div>
          </div>
        )}

        <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
          {/* Chat Panel */}
          <div className="flex h-[540px] flex-col rounded-xl border border-slate-800 bg-[#0f1624] lg:col-span-8">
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
                    {m.role}
                  </div>
                  <div className="whitespace-pre-wrap break-words">{m.content || (streaming ? "..." : "")}</div>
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
                      void handleSend();
                    }
                  }}
                  placeholder="Send a prompt to FluxGate..."
                  className="flex-1 resize-none rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-sm text-white outline-none focus:border-indigo-500"
                />
                {streaming ? (
                  <button
                    type="button"
                    onClick={() => abortRef.current?.abort()}
                    className="inline-flex items-center gap-1.5 rounded-lg bg-rose-600 px-4 text-xs font-semibold text-white hover:bg-rose-500"
                  >
                    <Square className="h-3.5 w-3.5" />
                    Stop
                  </button>
                ) : (
                  <button
                    type="button"
                    onClick={() => void handleSend()}
                    disabled={!apiKey.trim()}
                    className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-4 text-xs font-semibold text-white hover:bg-indigo-500 disabled:opacity-40"
                  >
                    <Send className="h-3.5 w-3.5" />
                    Send
                  </button>
                )}
              </div>
            </div>
          </div>

          {/* Telemetry Sidebar */}
          <div className="space-y-3 lg:col-span-4">
            <div className="rounded-xl border border-slate-800 bg-[#0f1624] p-4 text-xs">
              <div className="mb-2.5 flex items-center justify-between">
                <span className="font-semibold text-white">Route & Failover Trace</span>
                <span className="rounded bg-indigo-500/15 px-2 py-0.5 text-[11px] font-medium uppercase text-indigo-300">
                  {telemetry.phase}
                </span>
              </div>
              <dl className="space-y-2 tabular-nums">
                <div className="flex justify-between">
                  <dt className="text-slate-400">Request ID</dt>
                  <dd className="font-mono text-[11px] text-slate-200">
                    {telemetry.requestId ? `${telemetry.requestId.slice(0, 14)}...` : "-"}
                  </dd>
                </div>
                <div className="flex justify-between">
                  <dt className="text-slate-400">Selected Channel</dt>
                  <dd className="font-medium text-white">
                    {telemetry.channelId ? `#${telemetry.channelId} (${telemetry.provider})` : "-"}
                  </dd>
                </div>
                <div className="flex justify-between">
                  <dt className="text-slate-400">Failover Retries</dt>
                  <dd className={telemetry.retryCount > 0 ? "font-semibold text-amber-300" : "text-slate-200"}>
                    {telemetry.retryCount}
                  </dd>
                </div>
              </dl>
            </div>

            <div className="rounded-xl border border-slate-800 bg-[#0f1624] p-4 text-xs">
              <div className="mb-2.5 font-semibold text-white">Streaming Latency & Tokens</div>
              <dl className="space-y-2 tabular-nums">
                <div className="flex justify-between">
                  <dt className="text-slate-400">TTFT (First Token)</dt>
                  <dd className="font-semibold text-sky-300">{telemetry.ttftMs} ms</dd>
                </div>
                <div className="flex justify-between">
                  <dt className="text-slate-400">TPOT (Per Token)</dt>
                  <dd className="text-slate-200">{telemetry.tpotMs} ms/tok</dd>
                </div>
                <div className="flex justify-between">
                  <dt className="text-slate-400">Total Elapsed</dt>
                  <dd className="text-slate-200">{telemetry.totalElapsedMs} ms</dd>
                </div>
                <div className="flex justify-between border-t border-slate-800 pt-2">
                  <dt className="text-slate-400">Tokens (P + C = Total)</dt>
                  <dd className="font-medium text-white">
                    {telemetry.promptTokens} + {telemetry.completionTokens} = {telemetry.totalTokens}
                  </dd>
                </div>
              </dl>
            </div>

            <div className="rounded-xl border border-slate-800 bg-[#0f1624] p-4 text-xs">
              <div className="mb-2.5 font-semibold text-white">Two-Phase Quota Lifecycle</div>
              <div className="space-y-2 tabular-nums">
                <div className="flex items-center justify-between rounded-lg bg-[#090d16] px-3 py-2">
                  <span className="text-slate-400">1. Lua Reserve (Frozen)</span>
                  <span className="font-medium text-amber-300">{formatMicroQuota(telemetry.reservedQuota)}</span>
                </div>
                <div className="flex items-center justify-between rounded-lg bg-[#090d16] px-3 py-2">
                  <span className="text-slate-400">2. Lua Settle (Actual)</span>
                  <span className="font-medium text-rose-300">
                    {telemetry.settledQuota > 0 ? `-${formatMicroQuota(telemetry.settledQuota)}` : "-"}
                  </span>
                </div>
                <div className="flex items-center justify-between rounded-lg bg-[#090d16] px-3 py-2">
                  <span className="text-slate-400">3. Surplus Refunded</span>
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
