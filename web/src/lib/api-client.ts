const rawApiBase = process.env.NEXT_PUBLIC_API_BASE;
export const API_BASE = (
  rawApiBase !== undefined
    ? rawApiBase
    : typeof window !== "undefined" &&
        window.location.hostname !== "localhost" &&
        window.location.hostname !== "127.0.0.1"
      ? ""
      : "http://127.0.0.1:8080"
).replace(/\/+$/, "");

const ADMIN_TOKEN_KEY = "fluxgate_admin_token";
const PLAYGROUND_KEY_STORAGE = "fluxgate_playground_api_key";

export function getAdminToken(): string | null {
  if (typeof window === "undefined") return null;
  return window.localStorage.getItem(ADMIN_TOKEN_KEY);
}

export function setAdminToken(token: string): void {
  if (typeof window === "undefined") return;
  window.localStorage.setItem(ADMIN_TOKEN_KEY, token);
}

export function clearAdminToken(): void {
  if (typeof window === "undefined") return;
  window.localStorage.removeItem(ADMIN_TOKEN_KEY);
}

export function getSavedPlaygroundKey(): string {
  if (typeof window === "undefined") return "";
  return window.localStorage.getItem(PLAYGROUND_KEY_STORAGE) || "";
}

export function setSavedPlaygroundKey(rawKey: string): void {
  if (typeof window === "undefined") return;
  window.localStorage.setItem(PLAYGROUND_KEY_STORAGE, rawKey);
}

export class ApiError extends Error {
  status: number;
  code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

export async function adminFetch<T>(path: string, init: RequestInit = {}): Promise<T> {
  const token = getAdminToken();
  const headers = new Headers(init.headers || {});
  if (!headers.has("Content-Type") && init.body) {
    headers.set("Content-Type", "application/json");
  }
  if (token) {
    headers.set("Authorization", `Bearer ${token}`);
  }

  const resp = await fetch(`${API_BASE}${path}`, {
    ...init,
    headers,
    cache: "no-store",
  });

  if (resp.status === 401 && !path.startsWith("/api/admin/auth/")) {
    clearAdminToken();
    if (typeof window !== "undefined") {
      window.location.href = "/login";
    }
    throw new ApiError(401, "unauthorized", "登录态已过期，请重新登录");
  }

  const text = await resp.text();
  let parsed: unknown = {};
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      parsed = { message: text };
    }
  }

  if (!resp.ok) {
    const errObj = (parsed as { error?: { code?: string; message?: string }; message?: string })?.error;
    throw new ApiError(
      resp.status,
      errObj?.code || "api_error",
      errObj?.message || (parsed as { message?: string })?.message || `HTTP ${resp.status}`,
    );
  }
  return parsed as T;
}

