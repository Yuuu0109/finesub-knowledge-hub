/** Both downloaded and locally selected packages are hashed before use. */
export async function sha256(data: ArrayBuffer): Promise<string> {
  if (!globalThis.crypto?.subtle)
    throw Error("请通过 HTTPS 或本机地址校验下载包");
  const hash = await crypto.subtle.digest("SHA-256", data);
  return Array.from(new Uint8Array(hash), (byte) =>
    byte.toString(16).padStart(2, "0"),
  ).join("");
}
