"use client";

import clsx from "clsx";

interface BreakerBadgeProps {
  state: string;
  cooldownRemainingMs?: number;
}

export function BreakerBadge({ state, cooldownRemainingMs = 0 }: BreakerBadgeProps) {
  const remSec = cooldownRemainingMs > 0 ? Math.ceil(cooldownRemainingMs / 1000) : 0;

  switch (state) {
    case "closed":
      return (
        <span className="inline-flex items-center gap-1.5 rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2.5 py-0.5 text-xs font-medium text-emerald-300">
          <span className="h-1.5 w-1.5 rounded-full bg-emerald-400" />
          正常闭合 (健康)
        </span>
      );
    case "cooling_429":
      return (
        <span className="inline-flex items-center gap-1.5 rounded-full border border-amber-500/30 bg-amber-500/10 px-2.5 py-0.5 text-xs font-medium text-amber-300 tabular-nums">
          <span className="h-1.5 w-1.5 rounded-full bg-amber-400 animate-pulse" />
          L2 限流冷却 429{remSec > 0 ? ` (${remSec}s)` : ""}
        </span>
      );
    case "open":
      return (
        <span className="inline-flex items-center gap-1.5 rounded-full border border-orange-500/30 bg-orange-500/10 px-2.5 py-0.5 text-xs font-medium text-orange-300 tabular-nums">
          <span className="h-1.5 w-1.5 rounded-full bg-orange-400" />
          L3 熔断断开{remSec > 0 ? ` (${remSec}s)` : ""}
        </span>
      );
    case "half_open":
      return (
        <span className="inline-flex items-center gap-1.5 rounded-full border border-sky-500/30 bg-sky-500/10 px-2.5 py-0.5 text-xs font-medium text-sky-300">
          <span className="h-1.5 w-1.5 rounded-full bg-sky-400 animate-pulse" />
          L3 半开探测中
        </span>
      );
    case "hard_tripped":
      return (
        <span className="inline-flex items-center gap-1.5 rounded-full border border-rose-500/30 bg-rose-500/10 px-2.5 py-0.5 text-xs font-medium text-rose-300">
          <span className="h-1.5 w-1.5 rounded-full bg-rose-400" />
          L1 硬熔断摘除
        </span>
      );
    default:
      return (
        <span
          className={clsx(
            "inline-flex items-center gap-1.5 rounded-full border border-slate-600/40 bg-slate-700/30 px-2.5 py-0.5 text-xs font-medium text-slate-300",
          )}
        >
          <span className="h-1.5 w-1.5 rounded-full bg-slate-400" />
          {state === "disabled" || !state ? "已停用" : state}
        </span>
      );
  }
}
