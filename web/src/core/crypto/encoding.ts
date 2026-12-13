// E2EE 底层编码工具：base64url 与 UTF-8。不依赖任何第三方库。
const B64URL = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_'

// TS 6 的 Uint8Array 默认为 Uint8Array<ArrayBufferLike>，而 Web Crypto 的
// BufferSource 要求底层是 ArrayBuffer。统一复制成 ArrayBuffer 以兼容两者。
export function buf(v: Uint8Array): ArrayBuffer {
  return v.buffer.slice(v.byteOffset, v.byteOffset + v.byteLength) as ArrayBuffer
}

export function bytesToBase64Url(bytes: Uint8Array): string {
  let out = ''
  for (let i = 0; i < bytes.length; i += 3) {
    const a = bytes[i]!
    const b = i + 1 < bytes.length ? bytes[i + 1]! : 0
    const c = i + 2 < bytes.length ? bytes[i + 2]! : 0
    out += B64URL[a >> 2]
    out += B64URL[((a & 3) << 4) | (b >> 4)]
    out += i + 1 < bytes.length ? B64URL[((b & 15) << 2) | (c >> 6)] : ''
    out += i + 2 < bytes.length ? B64URL[c & 63] : ''
  }
  return out
}

export function base64UrlToBytes(s: string): Uint8Array {
  if (!/^[A-Za-z0-9_-]*$/.test(s)) throw new Error('invalid base64url')
  const out: number[] = []
  for (let i = 0; i < s.length; i += 4) {
    const c0 = B64URL.indexOf(s[i] ?? '')
    const c1 = B64URL.indexOf(s[i + 1] ?? '')
    const c2 = B64URL.indexOf(s[i + 2] ?? '')
    const c3 = B64URL.indexOf(s[i + 3] ?? '')
    if (c0 < 0 || (i + 1 < s.length && c1 < 0) || (i + 2 < s.length && c2 < 0) || (i + 3 < s.length && c3 < 0)) {
      throw new Error('invalid base64url')
    }
    out.push((c0 << 2) | (c1 >> 4))
    if (i + 2 < s.length) out.push(((c1 & 15) << 4) | (c2 >> 2))
    if (i + 3 < s.length) out.push(((c2 & 3) << 6) | c3)
  }
  return new Uint8Array(out)
}

const textEncoder = new TextEncoder()
const textDecoder = new TextDecoder()
export function utf8Encode(s: string): Uint8Array { return textEncoder.encode(s) }
export function utf8Decode(b: Uint8Array): string { return textDecoder.decode(buf(b)) }

export function concatBytes(...parts: Uint8Array[]): Uint8Array {
  const total = parts.reduce((n, p) => n + p.length, 0)
  const out = new Uint8Array(total)
  let offset = 0
  for (const p of parts) { out.set(p, offset); offset += p.length }
  return out
}
