import type { Metadata } from "next";
import "./globals.css";
import { ThemeProvider } from "@/components/ThemeProvider";

export const metadata: Metadata = {
  title: "FluxGate · 企业级大模型 API 网关",
  description: "高并发多租户大模型网关、分布式配额账本与三级熔断可观测控制台",
};

const THEME_INIT_SCRIPT = `(function(){try{var t=localStorage.getItem('fluxgate_theme');if(t==='dark'){document.documentElement.classList.add('dark');}else{document.documentElement.classList.remove('dark');}}catch(e){}})();`;

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="zh-CN" suppressHydrationWarning>
      <head>
        <script dangerouslySetInnerHTML={{ __html: THEME_INIT_SCRIPT }} />
      </head>
      <body className="min-h-screen bg-[#f4f6fb] text-slate-900 antialiased transition-colors duration-150 dark:bg-[#090d16] dark:text-slate-100">
        <ThemeProvider>{children}</ThemeProvider>
      </body>
    </html>
  );
}
