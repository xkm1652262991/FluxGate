import type { Metadata } from "next";
import "./globals.css";

export const metadata: Metadata = {
  title: "FluxGate · 企业级大模型 API 网关",
  description: "高并发多租户大模型网关、分布式配额账本与三级熔断可观测控制台",
};

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="zh-CN" className="dark">
      <body className="min-h-screen bg-[#090d16] text-slate-100 antialiased">{children}</body>
    </html>
  );
}
