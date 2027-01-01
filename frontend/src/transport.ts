import { call } from "mygo-runtime";
import { fetch as goFetch } from "@mygo-plugins/fetch";
import { apiUrl, confirmedTeamServer, DEFAULT_SERVER } from "./server.ts";

export async function restoreReviewSession(): Promise<boolean> {
  return !!(await call("shell.RestoreReviewSession", confirmedTeamServer()));
}

export function saveReviewSession(): Promise<void> {
  // Keep the desktop bridge signature without storing a separate admin name.
  return call("shell.SaveReviewSession", confirmedTeamServer(), "");
}

export function forgetReviewSession(adminOnly: boolean): Promise<void> {
  return call("shell.ForgetReviewSession", confirmedTeamServer(), adminOnly);
}

export function scopedDraftKey(key: string): string {
  return `${DEFAULT_SERVER}:${key}`;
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

export async function request(path: string, options: RequestInit = {}): Promise<Response> {
  confirmedTeamServer();
  try {
    return await goFetch(apiUrl(path), {
      ...options,
      // The Go cookie jar handles sessions. Never follow a redirect to another server.
      redirect: "manual",
      signal: options.signal || AbortSignal.timeout(120_000),
    });
  } catch {
    throw new Error("无法连接团队服务器，请检查网络和 HTTPS 证书");
  }
}
