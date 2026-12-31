import { call, isMyGo } from "mygo-runtime";
import { fetch as goFetch } from "@mygo-plugins/fetch";
import { apiUrl, DEFAULT_SERVER, normalizeServer } from "./server.ts";

/**
 * Whether the app runs in the desktop shell.
 *
 * `isMyGo()` is false in a browser, which is what the server deployment sees.
 * In the desktop app every request to the review server leaves from Go (the
 * MyGo fetch plugin), so it carries the session cookie of the previous
 * response, is not subject to CORS, and all of its response headers are
 * readable — the four properties the Tauri HTTP plugin used to provide.
 */
export const desktop = isMyGo();
const serverKey = "finesub-review.server";
let server = desktop ? savedServer() : "";

export function savedServer(): string {
  return localStorage.getItem(serverKey) || DEFAULT_SERVER;
}

/** Only an explicit override belongs in the address field and login dialog. */
export function customServer(): string {
  const value = savedServer();
  return value === DEFAULT_SERVER || value === DEFAULT_SERVER + "/" ? "" : value;
}

export function restoreReviewSession(): Promise<boolean> {
  return call<boolean>("shell.RestoreReviewSession", server);
}

export function rememberDevice(enabled: boolean): Promise<void> {
  return call("shell.RememberDevice", server, enabled);
}

export function forgetReviewSession(adminOnly: boolean): Promise<void> {
  return call("shell.ForgetReviewSession", server, adminOnly);
}

export function selectServer(value: string): void {
  const next = normalizeServer(value);
  const changed = savedServer() !== next;
  if (next === DEFAULT_SERVER) localStorage.removeItem(serverKey);
  else localStorage.setItem(serverKey, next);
  server = next;
  if (changed) location.hash = "";
}

export function scopedDraftKey(key: string): string {
  return desktop ? `${server}:${key}` : key;
}

// MyGo JSON-encodes call arguments. Go decodes []byte from a Base64 string,
// while JSON.stringify(Uint8Array) would send an object with numeric keys.
export function saveDesktopDownload(name: string, bytes: Uint8Array): Promise<string> {
  const native = (bytes as Uint8Array & { toBase64?: () => string }).toBase64;
  if (native) return call("shell.SaveDownload", name, native.call(bytes));
  // Older WebView2 versions need btoa. Keep each non-final chunk divisible
  // by three so only the very last one can introduce Base64 padding.
  const chunks: string[] = [];
  const size = 3 * 8192;
  for (let i = 0; i < bytes.length; i += size) {
    chunks.push(btoa(String.fromCharCode(...bytes.subarray(i, i + size))));
  }
  return call("shell.SaveDownload", name, chunks.join(""));
}

/** Request options shared by the app and the connection probe. */
function desktopOptions(seconds: number, options: RequestInit = {}): RequestInit {
  return {
    ...options,
    // Cookies are those of the Go client's jar; the plugin ignores
    // `credentials`, and the Go side sends the stored session cookie.
    redirect: "manual",
    signal: options.signal || AbortSignal.timeout(seconds * 1000),
  };
}

export async function request(path: string, options: RequestInit = {}): Promise<Response> {
  if (!desktop) return fetch("/api" + path, { ...options, credentials: "same-origin" });
  try {
    return await goFetch(apiUrl(server, path), desktopOptions(120, options));
  } catch {
    throw new Error("无法连接团队服务器，请检查网络、服务器地址和 HTTPS 证书");
  }
}

export async function probeServer(value: string): Promise<void> {
  const response = await goFetch(apiUrl(value, "/bootstrap"), desktopOptions(15));
  if (!response.ok) throw new Error(`连接失败（HTTP ${response.status}）`);
  const body = await response.json();
  if (typeof body.initialized !== "boolean" || typeof body.access_configured !== "boolean")
    throw new Error("该地址不是兼容的 FineSub Knowledge Hub 服务");
}
