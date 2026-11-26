import type { Metadata } from "next";
import "./globals.css";

export const metadata: Metadata = {
  title: "FluxGate · Enterprise LLM Gateway",
  description: "High-concurrency multi-tenant LLM API gateway, distributed quota ledger, and circuit-breaker observability console.",
};

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en" className="dark">
      <body className="min-h-screen bg-[#090d16] text-slate-100 antialiased">{children}</body>
    </html>
  );
}
