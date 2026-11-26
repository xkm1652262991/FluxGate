"use client";

import { useCallback, useEffect, useState } from "react";
import { Pause, Play, Plus, RotateCcw, Trash2, X } from "lucide-react";

import { AppShell } from "@/components/AppShell";
import { BreakerBadge } from "@/components/BreakerBadge";
import {
  createChannel,
  deleteChannel,
  listChannelRuntimeStats,
  listChannels,
  resetChannelBreaker,
  updateChannel,
} from "@/lib/api";
import type { Channel, ChannelRuntimeStat } from "@/lib/types";

interface ChannelModalState {
  open: boolean;
  editingId: number | null;
  name: string;
  provider_type: string;
  base_url: string;
  api_key: string;
  modelsText: string;
  tierGroupsText: string;
  priority: number;
  weight: number;
}

const EMPTY_MODAL: ChannelModalState = {
  open: false,
  editingId: null,
  name: "",
  provider_type: "openai",
  base_url: "http://127.0.0.1:19090",
  api_key: "",
  modelsText: "gpt-4o, gpt-4o-mini",
  tierGroupsText: "default, vip, enterprise",
  priority: 10,
  weight: 100,
};

export default function ChannelsPage() {
  const [channels, setChannels] = useState<Channel[]>([]);
  const [statsMap, setStatsMap] = useState<Record<number, ChannelRuntimeStat>>({});
  const [autoPoll, setAutoPoll] = useState(true);
  const [modal, setModal] = useState<ChannelModalState>(EMPTY_MODAL);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  const loadAll = useCallback(async () => {
    try {
      const [chs, rt] = await Promise.all([listChannels(), listChannelRuntimeStats()]);
      setChannels(chs);
      const map: Record<number, ChannelRuntimeStat> = {};
      for (const s of rt) map[s.channel_id] = s;
      setStatsMap(map);
      setError("");
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load channels");
    }
  }, []);

  useEffect(() => {
    void loadAll();
    if (!autoPoll) return;
    const timer = setInterval(() => void loadAll(), 3000);
    return () => clearInterval(timer);
  }, [loadAll, autoPoll]);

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

      if (modal.editingId === null) {
        await createChannel({
          name: modal.name,
          provider_type: modal.provider_type,
          base_url: modal.base_url,
          api_key: modal.api_key || "sk-mock",
          models,
          tier_groups: tierGroups,
          priority: Number(modal.priority),
          weight: Number(modal.weight),
        });
      } else {
        await updateChannel(modal.editingId, {
          name: modal.name,
          provider_type: modal.provider_type,
          base_url: modal.base_url,
          ...(modal.api_key.trim() ? { api_key: modal.api_key.trim() } : {}),
          models,
          tier_groups: tierGroups,
          priority: Number(modal.priority),
          weight: Number(modal.weight),
        });
      }
      setModal(EMPTY_MODAL);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to save channel");
    } finally {
      setSaving(false);
    }
  };

  const handleResetBreaker = async (id: number) => {
    try {
      await resetChannelBreaker(id);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Reset failed");
    }
  };

  const handleToggleEnable = async (ch: Channel) => {
    try {
      await updateChannel(ch.id, { status: ch.status === 1 ? 2 : 1 });
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Toggle status failed");
    }
  };

  const handleDelete = async (id: number) => {
    try {
      await deleteChannel(id);
      await loadAll();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Delete failed");
    }
  };

  const statList = Object.values(statsMap);
  const healthyCount = statList.filter((s) => s.breaker_state === "closed").length;
  const coolingCount = statList.filter((s) => s.breaker_state === "cooling_429").length;
  const openCount = statList.filter((s) => s.breaker_state === "open" || s.breaker_state === "half_open").length;
  const hardCount = statList.filter((s) => s.breaker_state === "hard_tripped").length;

  return (
    <AppShell>
      <div className="space-y-6">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div>
            <h1 className="text-2xl font-semibold tracking-tight text-white">
              Channels & 3-Tier Circuit Breakers
            </h1>
            <p className="text-sm text-slate-400">
              Live Peak-EWMA TTFT/TPOT scoring, P2C active inflight balance, and L1/L2/L3 breaker states
            </p>
          </div>
          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => setAutoPoll((p) => !p)}
              className="inline-flex items-center gap-1.5 rounded-lg border border-slate-800 bg-[#0f1624] px-3 py-2 text-xs font-medium text-slate-300 hover:bg-slate-800"
            >
              {autoPoll ? <Pause className="h-3.5 w-3.5 text-emerald-400" /> : <Play className="h-3.5 w-3.5" />}
              {autoPoll ? "Live 3s Poll" : "Paused"}
            </button>
            <button
              type="button"
              onClick={() => setModal({ ...EMPTY_MODAL, open: true })}
              className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3.5 py-2 text-xs font-semibold text-white hover:bg-indigo-500"
            >
              <Plus className="h-4 w-4" />
              Add Channel
            </button>
          </div>
        </div>

        {/* Summary Pills */}
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
          <div className="rounded-xl border border-slate-800 bg-[#0f1624] p-3.5">
            <div className="text-xs text-slate-400">Closed (Healthy)</div>
            <div className="mt-1 text-xl font-semibold text-emerald-300 tabular-nums">{healthyCount}</div>
          </div>
          <div className="rounded-xl border border-slate-800 bg-[#0f1624] p-3.5">
            <div className="text-xs text-slate-400">L2 Cooling (429)</div>
            <div className="mt-1 text-xl font-semibold text-amber-300 tabular-nums">{coolingCount}</div>
          </div>
          <div className="rounded-xl border border-slate-800 bg-[#0f1624] p-3.5">
            <div className="text-xs text-slate-400">L3 Open / Probing</div>
            <div className="mt-1 text-xl font-semibold text-orange-300 tabular-nums">{openCount}</div>
          </div>
          <div className="rounded-xl border border-slate-800 bg-[#0f1624] p-3.5">
            <div className="text-xs text-slate-400">L1 Hard Tripped</div>
            <div className="mt-1 text-xl font-semibold text-rose-300 tabular-nums">{hardCount}</div>
          </div>
        </div>

        {error && (
          <div className="rounded-xl border border-rose-500/30 bg-rose-500/10 px-4 py-3 text-xs text-rose-300">
            {error}
          </div>
        )}

        <div className="overflow-x-auto rounded-xl border border-slate-800/80 bg-[#0f1624]">
          <table className="w-full text-left text-xs">
            <thead className="border-b border-slate-800/80 text-slate-400">
              <tr>
                <th className="px-4 py-3 font-medium">Channel</th>
                <th className="px-4 py-3 font-medium">Models & Endpoint</th>
                <th className="px-4 py-3 font-medium">Prio / Wt</th>
                <th className="px-4 py-3 font-medium">Inflight</th>
                <th className="px-4 py-3 font-medium">EWMA TTFT / TPOT</th>
                <th className="px-4 py-3 font-medium">P2C Cost</th>
                <th className="px-4 py-3 font-medium">Circuit Breaker</th>
                <th className="px-4 py-3 text-right font-medium">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-800/60 tabular-nums">
              {channels.length === 0 ? (
                <tr>
                  <td colSpan={8} className="px-4 py-10 text-center text-slate-500">
                    No channels found. Add one or bootstrap from the Dashboard.
                  </td>
                </tr>
              ) : (
                channels.map((ch) => {
                  const st = statsMap[ch.id];
                  return (
                    <tr key={ch.id} className="hover:bg-slate-800/30">
                      <td className="px-4 py-3">
                        <div className="font-semibold text-white">
                          #{ch.id} {ch.name}
                        </div>
                        <div className="mt-0.5 text-[11px] uppercase tracking-wider text-indigo-300">
                          {ch.provider_type}
                        </div>
                      </td>
                      <td className="px-4 py-3">
                        <div className="flex flex-wrap gap-1">
                          {ch.models.map((m) => (
                            <span key={m} className="rounded bg-slate-800 px-1.5 py-0.5 text-[11px] text-slate-200">
                              {m}
                            </span>
                          ))}
                        </div>
                        <div className="mt-1 font-mono text-[11px] text-slate-500">{ch.base_url}</div>
                      </td>
                      <td className="px-4 py-3 text-slate-300">
                        P{ch.priority} / W{ch.weight}
                      </td>
                      <td className="px-4 py-3 font-medium text-slate-200">{st ? st.inflight : 0}</td>
                      <td className="px-4 py-3 text-slate-300">
                        {st ? `${st.ewma_ttft_ms.toFixed(0)}ms / ${st.ewma_tpot_ms.toFixed(1)}ms` : "-"}
                      </td>
                      <td className="px-4 py-3 font-mono text-slate-200">
                        {st ? st.cost_score.toFixed(2) : "-"}
                      </td>
                      <td className="px-4 py-3">
                        <BreakerBadge
                          state={st?.breaker_state || (ch.status === 1 ? "closed" : "disabled")}
                          cooldownRemainingMs={st?.cooldown_remaining_ms}
                        />
                        {(st?.trip_reason || ch.trip_reason) && (
                          <div className="mt-1 text-[11px] text-slate-400">
                            {st?.trip_reason || ch.trip_reason}
                          </div>
                        )}
                      </td>
                      <td className="px-4 py-3 text-right">
                        <div className="inline-flex items-center gap-1.5">
                          <button
                            type="button"
                            onClick={() => void handleResetBreaker(ch.id)}
                            title="Reset Circuit Breaker"
                            className="inline-flex items-center gap-1 rounded border border-slate-700 bg-slate-800/80 px-2 py-1 text-[11px] text-slate-200 hover:bg-slate-700"
                          >
                            <RotateCcw className="h-3 w-3" />
                            Reset
                          </button>
                          <button
                            type="button"
                            onClick={() => void handleToggleEnable(ch)}
                            className="rounded border border-slate-700 px-2 py-1 text-[11px] text-slate-300 hover:bg-slate-800"
                          >
                            {ch.status === 1 ? "Disable" : "Enable"}
                          </button>
                          <button
                            type="button"
                            onClick={() =>
                              setModal({
                                open: true,
                                editingId: ch.id,
                                name: ch.name,
                                provider_type: ch.provider_type,
                                base_url: ch.base_url,
                                api_key: "",
                                modelsText: ch.models.join(", "),
                                tierGroupsText: (ch.tier_groups || ["default"]).join(", "),
                                priority: ch.priority,
                                weight: ch.weight,
                              })
                            }
                            className="rounded border border-slate-700 px-2 py-1 text-[11px] text-slate-300 hover:bg-slate-800"
                          >
                            Edit
                          </button>
                          <button
                            type="button"
                            onClick={() => void handleDelete(ch.id)}
                            className="rounded border border-rose-500/30 p-1 text-rose-300 hover:bg-rose-500/15"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* Add / Edit Modal */}
      {modal.open && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 px-4">
          <div className="w-full max-w-lg rounded-2xl border border-slate-700 bg-[#0f1624] p-6 shadow-2xl">
            <div className="mb-4 flex items-center justify-between">
              <h2 className="text-lg font-semibold text-white">
                {modal.editingId ? `Edit Channel #${modal.editingId}` : "Add Upstream Channel"}
              </h2>
              <button type="button" onClick={() => setModal(EMPTY_MODAL)} className="text-slate-400 hover:text-white">
                <X className="h-5 w-5" />
              </button>
            </div>
            <form onSubmit={handleSave} className="space-y-3.5 text-xs">
              <div className="grid grid-cols-2 gap-3">
                <div>
                  <label className="mb-1 block text-slate-300">Name</label>
                  <input
                    required
                    value={modal.name}
                    onChange={(e) => setModal({ ...modal, name: e.target.value })}
                    className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-slate-100"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-slate-300">Provider Type</label>
                  <select
                    value={modal.provider_type}
                    onChange={(e) => setModal({ ...modal, provider_type: e.target.value })}
                    className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-slate-100"
                  >
                    <option value="openai">openai</option>
                    <option value="anthropic">anthropic</option>
                    <option value="mock">mock</option>
                  </select>
                </div>
              </div>
              <div>
                <label className="mb-1 block text-slate-300">Base URL</label>
                <input
                  required
                  value={modal.base_url}
                  onChange={(e) => setModal({ ...modal, base_url: e.target.value })}
                  className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-slate-100"
                />
              </div>
              <div>
                <label className="mb-1 block text-slate-300">
                  Upstream API Key {modal.editingId ? "(leave blank to keep unchanged)" : ""}
                </label>
                <input
                  type="password"
                  value={modal.api_key}
                  onChange={(e) => setModal({ ...modal, api_key: e.target.value })}
                  placeholder="sk-..."
                  className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-slate-100"
                />
              </div>
              <div>
                <label className="mb-1 block text-slate-300">Supported Models (comma separated)</label>
                <input
                  required
                  value={modal.modelsText}
                  onChange={(e) => setModal({ ...modal, modelsText: e.target.value })}
                  className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-slate-100"
                />
              </div>
              <div className="grid grid-cols-3 gap-3">
                <div>
                  <label className="mb-1 block text-slate-300">Tier Groups</label>
                  <input
                    value={modal.tierGroupsText}
                    onChange={(e) => setModal({ ...modal, tierGroupsText: e.target.value })}
                    className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-slate-100"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-slate-300">Priority</label>
                  <input
                    type="number"
                    value={modal.priority}
                    onChange={(e) => setModal({ ...modal, priority: Number(e.target.value) })}
                    className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-slate-100"
                  />
                </div>
                <div>
                  <label className="mb-1 block text-slate-300">Weight</label>
                  <input
                    type="number"
                    value={modal.weight}
                    onChange={(e) => setModal({ ...modal, weight: Number(e.target.value) })}
                    className="w-full rounded-lg border border-slate-700 bg-[#090d16] px-3 py-2 text-slate-100"
                  />
                </div>
              </div>
              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setModal(EMPTY_MODAL)}
                  className="rounded-lg border border-slate-700 px-4 py-2 text-slate-300 hover:bg-slate-800"
                >
                  Cancel
                </button>
                <button
                  type="submit"
                  disabled={saving}
                  className="rounded-lg bg-indigo-600 px-4 py-2 font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
                >
                  {saving ? "Saving..." : "Save Channel"}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </AppShell>
  );
}
