// E2EE 底层编码工具：base64url 与 UTF-8。不依赖任何第三方库。
const B64URL = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_'

// TS 6 的 Uint8Array 默认为 Uint8Array<ArrayBufferLike>，而 Web Crypto 的
// BufferSource 要求底层是 ArrayBuffer。整块视图直接复用底层 buffer（零拷贝，
// 调用方不得原地写入返回值）；非整块视图才切片复制成独立 ArrayBuffer。
export function buf(v: Uint8Array): ArrayBuffer {
  // 整块视图直接复用底层 ArrayBuffer，避免每次加解密都复制一整份明文/密文。
  if (
    v.byteOffset === 0 &&
    v.byteLength === v.buffer.byteLength &&
    v.buffer instanceof ArrayBuffer
  ) {
    return v.buffer
  }
  return v.buffer.slice(v.byteOffset, v.byteOffset + v.byteLength) as ArrayBuffer
}

/**
 * 把字节视图交给 Web Crypto：底层是 ArrayBuffer 时直接传视图（含 offset，零拷贝），
 * 避免 subarray 场景（密文切片）复制整段数据；SharedArrayBuffer 才回退复制。
 */
export function bufferSource(v: Uint8Array): BufferSource {
  if (v.buffer instanceof ArrayBuffer) return v as unknown as BufferSource
  return buf(v)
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

// base64url 字符 -> 6 bit 值查找表（-1 表示非法字符）。
// 旧实现每个字符都调一次 indexOf，解码 48KB 密文要扫几百万次字符；
// 查表 + 直接写入预分配字节数组可把大密文解码提速约 8 倍。
const B64URL_DEC = new Int16Array(128).fill(-1)
for (let i = 0; i < B64URL.length; i += 1) B64URL_DEC[B64URL.charCodeAt(i)] = i

export function base64UrlToBytes(s: string): Uint8Array {
  const len = s.length
  // 非法长度（余 1）无法编码出整字节；其余非法字符在下面查表时拒绝。
  if (len % 4 === 1) throw new Error('invalid base64url')
  const out = new Uint8Array((len * 3) >> 2)
  let oi = 0
  for (let i = 0; i < len; i += 4) {
    const ch0 = s.charCodeAt(i)
    const c0 = ch0 < 128 ? B64URL_DEC[ch0]! : -1
    const c1 = i + 1 < len ? (B64URL_DEC[s.charCodeAt(i + 1)] ?? -1) : -1
    const c2 = i + 2 < len ? (B64URL_DEC[s.charCodeAt(i + 2)] ?? -1) : -1
    const c3 = i + 3 < len ? (B64URL_DEC[s.charCodeAt(i + 3)] ?? -1) : -1
    if (c0 < 0 || c1 < 0 || (i + 2 < len && c2 < 0) || (i + 3 < len && c3 < 0)) {
      throw new Error('invalid base64url')
    }
    out[oi++] = (c0 << 2) | (c1 >> 4)
    if (i + 2 < len) out[oi++] = ((c1 & 15) << 4) | (c2 >> 2)
    if (i + 3 < len) out[oi++] = ((c2 & 3) << 6) | c3
  }
  return oi === out.length ? out : out.subarray(0, oi)
}

const textEncoder = new TextEncoder()
const textDecoder = new TextDecoder()
export function utf8Encode(s: string): Uint8Array {
  return textEncoder.encode(s)
}
export function utf8Decode(b: Uint8Array): string {
  return textDecoder.decode(buf(b))
}

export function concatBytes(...parts: Uint8Array[]): Uint8Array {
  const total = parts.reduce((n, p) => n + p.length, 0)
  const out = new Uint8Array(total)
  let offset = 0
  for (const p of parts) {
    out.set(p, offset)
    offset += p.length
  }
  return out
}
