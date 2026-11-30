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
  KeySquare,
  Layers,
  LogOut,
  Network,
  TerminalSquare,
} from "lucide-react";

import { ThemeToggle } from "@/components/ThemeToggle";
import { clearAdminToken, fetchHealth, getAdminToken } from "@/lib/api";
import type { HealthStatus } from "@/lib/types";

const NAV_ITEMS = [
  { href: "/dashboard", label: "可观测大盘", sub: "吞吐指标 · 延迟分布", icon: Activity },
  { href: "/logs", label: "调用日志与排障", sub: "全链路追踪 · 重试回放", icon: FileSearch },
  { href: "/alerts", label: "监控与告警中心", sub: "Prometheus · Webhook", icon: BellRing },
  { href: "/credentials", label: "外部凭证库", sub: "云厂商外部 Key 托管", icon: KeySquare },
  { href: "/channels", label: "上游渠道与熔断", sub: "微软云 · 移动云 · 私有云", icon: Network },
  { href: "/models", label: "模型管理", sub: "多云目录 · 映射与定价", icon: Layers },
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
      <div className="flex min-h-screen items-center justify-center bg-[#f4f6fb] text-slate-500 dark:bg-[#090d16] dark:text-slate-400">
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
    <div className="flex min-h-screen bg-[#f4f6fb] text-slate-900 dark:bg-[#090d16] dark:text-slate-100">
      <aside className="sticky top-0 flex h-screen w-64 shrink-0 flex-col border-r border-slate-200 bg-white dark:border-slate-800/80 dark:bg-[#0c121e]">
        <div className="flex items-center gap-3 border-b border-slate-200 px-5 py-4 dark:border-slate-800/80">
          <div className="flex h-9 w-9 items-center justify-center rounded-lg bg-indigo-50 text-indigo-600 ring-1 ring-indigo-200 dark:bg-indigo-500/20 dark:text-indigo-400 dark:ring-indigo-500/40">
            <Cpu className="h-5 w-5" />
          </div>
          <div>
            <div className="text-base font-semibold tracking-tight text-slate-900 dark:text-white">FluxGate</div>
            <div className="text-[11px] font-medium text-slate-500 dark:text-slate-400">企业级大模型网关</div>
          </div>
        </div>

        <nav className="flex-1 space-y-1.5 overflow-y-auto p-3">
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
                    ? "bg-indigo-50 text-indigo-700 ring-1 ring-indigo-200 dark:bg-indigo-500/15 dark:text-indigo-300 dark:ring-indigo-500/30"
                    : "text-slate-600 hover:bg-slate-100 hover:text-slate-900 dark:text-slate-400 dark:hover:bg-slate-800/50 dark:hover:text-slate-200",
                )}
              >
                <Icon className="h-4 w-4 shrink-0" />
                <div className="min-w-0">
                  <div className="text-sm font-medium leading-tight">{item.label}</div>
                  <div className={clsx("text-[11px]", active ? "text-indigo-500 dark:text-indigo-300/80" : "text-slate-400 dark:text-slate-500")}>
                    {item.sub}
                  </div>
                </div>
              </Link>
            );
          })}
        </nav>

        <div className="space-y-3 border-t border-slate-200 p-4 dark:border-slate-800/80">
          <div className="rounded-lg border border-slate-200 bg-slate-50 px-3 py-2.5 text-xs dark:border-slate-800 dark:bg-[#090d16]">
            <div className="flex items-center justify-between">
              <span className="text-slate-500 dark:text-slate-400">网关状态</span>
              <span className="flex items-center gap-1.5 font-medium text-slate-800 dark:text-slate-100">
                <span
                  className={clsx(
                    "h-2 w-2 rounded-full",
                    healthErr ? "bg-rose-500 dark:bg-rose-400" : health ? "bg-emerald-500 dark:bg-emerald-400" : "bg-amber-500 dark:bg-amber-400",
                  )}
                />
                {healthErr ? "离线" : health ? "在线" : "检测中"}
              </span>
            </div>
            {health && (
              <div className="mt-1.5 flex items-center justify-between gap-2 text-[11px] text-slate-500">
                <span>{health.version}</span>
                <span className="rounded bg-slate-200/80 px-1.5 py-0.5 text-slate-700 dark:bg-slate-800 dark:text-slate-300">{modeLabel}</span>
              </div>
            )}
          </div>

          <ThemeToggle />

          <button
            type="button"
            onClick={handleLogout}
            className="flex w-full items-center justify-center gap-2 rounded-lg border border-slate-200 bg-white px-3 py-2 text-xs font-medium text-slate-600 transition hover:bg-slate-100 hover:text-slate-900 dark:border-slate-800 dark:bg-transparent dark:text-slate-300 dark:hover:bg-slate-800/70 dark:hover:text-white"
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
