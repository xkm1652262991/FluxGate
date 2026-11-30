"use client";

import { Moon, Sun } from "lucide-react";

import { useTheme } from "./ThemeProvider";

export function ThemeToggle({ compact = false }: { compact?: boolean }) {
  const { theme, setTheme, toggleTheme } = useTheme();
  const isDark = theme === "dark";

  if (compact) {
    return (
      <button
        type="button"
        onClick={toggleTheme}
        title={isDark ? "切换至亮色主题" : "切换至暗色主题"}
        className="inline-flex items-center gap-1.5 rounded-full border border-slate-200 bg-white/90 px-3 py-1.5 text-xs font-medium text-slate-700 shadow-sm backdrop-blur transition hover:border-slate-300 hover:bg-white dark:border-slate-700 dark:bg-[#0f1624]/90 dark:text-slate-200 dark:hover:border-slate-600 dark:hover:bg-slate-800"
      >
        {isDark ? (
          <>
            <Sun className="h-3.5 w-3.5 text-amber-400" />
            <span>亮色主题</span>
          </>
        ) : (
          <>
            <Moon className="h-3.5 w-3.5 text-indigo-500" />
            <span>暗色主题</span>
          </>
        )}
      </button>
    );
  }

  return (
    <div
      className="grid grid-cols-2 gap-1 rounded-lg border border-slate-200 bg-slate-100 p-1 text-xs dark:border-slate-800 dark:bg-[#090d16]"
      role="group"
      aria-label="界面主题切换"
    >
      <button
        type="button"
        onClick={() => setTheme("light")}
        className={`flex items-center justify-center gap-1.5 rounded-md py-1.5 font-medium transition ${
          !isDark
            ? "bg-white text-indigo-600 shadow-sm ring-1 ring-slate-200/80"
            : "text-slate-400 hover:text-slate-200"
        }`}
      >
        <Sun className="h-3.5 w-3.5" />
        亮色
      </button>
      <button
        type="button"
        onClick={() => setTheme("dark")}
        className={`flex items-center justify-center gap-1.5 rounded-md py-1.5 font-medium transition ${
          isDark
            ? "bg-slate-800 text-indigo-300 shadow-sm ring-1 ring-slate-700"
            : "text-slate-600 hover:text-slate-900"
        }`}
      >
        <Moon className="h-3.5 w-3.5" />
        暗色
      </button>
    </div>
  );
}
