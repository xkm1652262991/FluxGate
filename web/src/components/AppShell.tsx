"use client";

import { useEffect, useState } from "react";
import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import clsx from "clsx";
import {
  Activity,
  BellRing,
  Cpu,
  FileSearch,
  KeyRound,
  LogOut,
  Network,
  TerminalSquare,
} from "lucide-react";

import { clearAdminToken, fetchHealth, getAdminToken } from "@/lib/api";
import type { HealthStatus } from "@/lib/types";

const NAV_ITEMS = [
  { href: "/dashboard", label: "可观测大盘", sub: "吞吐指标 · 延迟分布", icon: Activity },
  { href: "/logs", label: "调用日志与排障", sub: "全链路追踪 · 重试回放", icon: FileSearch },
  { href: "/alerts", label: "监控与告警中心", sub: "Prometheus · Webhook", icon: BellRing },
  { href: "/channels", label: "上游渠道与熔断", sub: "EWMA · P2C · 模型定价", icon: Network },
  { href: "/tenants", label: "租户与配额账本", sub: "密钥 · 周期预算自动清零", icon: KeyRound },
  { href: "/playground", label: "流式演练场", sub: "多协议实时遥测", icon: TerminalSquare },
];

export function AppShell({ children }: { children: React.ReactNode }) {
  const pathname = usePathname();
  const router = useRouter();
  const [ready, setReady] = useState(false);
  const [health, setHealth] = useState<HealthStatus | null>(null);
  const [healthErr, setHealthErr] = useState(false);

  useEffect(() => {
    const token = getAdminToken();
    if (!token) {
      router.replace("/login");
      return;
    }
    setReady(true);

    let cancelled = false;
    const poll = async () => {
      try {
        const h = await fetchHealth();
        if (!cancelled) {
          setHealth(h);
          setHealthErr(false);
        }
      } catch {
        if (!cancelled) setHealthErr(true);
      }
    };
    void poll();
    const timer = setInterval(poll, 10000);
    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  }, [router]);

  const handleLogout = () => {
    clearAdminToken();
    router.replace("/login");
  };

  if (!ready) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-[#090d16] text-slate-400">
        正在验证登录状态...
      </div>
    );
  }

  const modeLabel =
    health?.mode === "production"
      ? health.kafka_enabled
        ? "生产完全体 (MySQL+Redis+Kafka)"
        : "生产模式 (MySQL+Redis)"
      : health?.mode === "embedded"
        ? "内嵌模式"
        : health?.mode;

  return (
    <div className="flex min-h-screen bg-[#090d16] text-slate-100">
      <aside className="sticky top-0 flex h-screen w-64 shrink-0 flex-col border-r border-slate-800/80 bg-[#0c121e]">
        <div className="flex items-center gap-3 border-b border-slate-800/80 px-5 py-4">
          <div className="flex h-9 w-9 items-center justify-center rounded-lg bg-indigo-500/20 text-indigo-400 ring-1 ring-indigo-500/40">
            <Cpu className="h-5 w-5" />
          </div>
          <div>
            <div className="text-base font-semibold tracking-tight text-white">FluxGate</div>
            <div className="text-[11px] font-medium text-slate-400">企业级大模型网关</div>
          </div>
        </div>

        <nav className="flex-1 space-y-1.5 p-3">
          {NAV_ITEMS.map((item) => {
            const active = pathname === item.href || pathname.startsWith(item.href + "/");
            const Icon = item.icon;
            return (
              <Link
                key={item.href}
                href={item.href}
                className={clsx(
                  "flex items-center gap-3 rounded-lg px-3 py-2.5 transition-colors",
                  active
                    ? "bg-indigo-500/15 text-indigo-300 ring-1 ring-indigo-500/30"
                    : "text-slate-400 hover:bg-slate-800/50 hover:text-slate-200",
                )}
              >
                <Icon className="h-4 w-4 shrink-0" />
                <div className="min-w-0">
                  <div className="text-sm font-medium leading-tight">{item.label}</div>
                  <div className="text-[11px] text-slate-500">{item.sub}</div>
                </div>
              </Link>
            );
          })}
        </nav>

        <div className="border-t border-slate-800/80 p-4 space-y-3">
          <div className="rounded-lg border border-slate-800 bg-[#090d16] px-3 py-2.5 text-xs">
            <div className="flex items-center justify-between">
              <span className="text-slate-400">网关状态</span>
              <span className="flex items-center gap-1.5 font-medium">
                <span
                  className={clsx(
                    "h-2 w-2 rounded-full",
                    healthErr ? "bg-rose-400" : health ? "bg-emerald-400" : "bg-amber-400",
                  )}
                />
                {healthErr ? "离线" : health ? "在线" : "检测中"}
              </span>
            </div>
            {health && (
              <div className="mt-1.5 flex items-center justify-between gap-2 text-[11px] text-slate-500">
                <span>{health.version}</span>
                <span className="rounded bg-slate-800 px-1.5 py-0.5 text-slate-300">{modeLabel}</span>
              </div>
            )}
          </div>

          <button
            type="button"
            onClick={handleLogout}
            className="flex w-full items-center justify-center gap-2 rounded-lg border border-slate-800 px-3 py-2 text-xs font-medium text-slate-300 transition hover:bg-slate-800/70 hover:text-white"
          >
            <LogOut className="h-3.5 w-3.5" />
            退出登录
          </button>
        </div>
      </aside>

      <main className="flex-1 overflow-x-hidden">
        <div className="mx-auto max-w-7xl px-6 py-6">{children}</div>
      </main>
    </div>
  );
}
