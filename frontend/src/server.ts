export const DEFAULT_SERVER = "https://49.234.185.63";

const defaultHost = new URL(DEFAULT_SERVER).hostname;

/** Connection errors can include both the request URL and the dialled host. */
export function redactDefaultServer(message: string): string {
  return message.replaceAll(DEFAULT_SERVER, "团队服务器").replaceAll(defaultHost, "团队服务器");
}

export function apiUrl(path: string): string {
  if (!path.startsWith("/") || path.startsWith("//") || /[\\#\s]/.test(path))
    throw new Error("无效的 API 路径");
  const url = new URL("/api" + path, DEFAULT_SERVER);
  if (url.origin !== DEFAULT_SERVER || !url.pathname.startsWith("/api/"))
    throw new Error("API 路径不能离开团队服务");
  return url.href;
}

export function downloadFilename(header: string | null, fallback: string): string {
  const encoded = header?.match(/filename\*=UTF-8''([^;]+)/i)?.[1];
  const plain = header?.match(/filename="([^"]+)"/i)?.[1];
  let name = plain || fallback;
  if (encoded) {
    try { name = decodeURIComponent(encoded); } catch { /* use fallback */ }
  }
  return name.replace(/[<>:"/\\|?*\x00-\x1f]/g, "_").slice(0, 180) || "download";
}
