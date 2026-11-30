"use client";

import { useEffect } from "react";
import { useRouter } from "next/navigation";
import { getAdminToken } from "@/lib/api";

export default function HomePage() {
  const router = useRouter();
  useEffect(() => {
    router.replace(getAdminToken() ? "/dashboard" : "/login");
  }, [router]);

  return (
    <div className="flex min-h-screen items-center justify-center bg-[#f4f6fb] text-sm text-slate-500 dark:bg-[#090d16] dark:text-slate-400">
      正在跳转至 FluxGate 控制台...
    </div>
  );
}
