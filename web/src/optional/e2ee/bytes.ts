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
  // SAFETY: 已确认 v.buffer 是 ArrayBuffer，Uint8Array 本身就是合法的 BufferSource
  // （ArrayBufferView）。TS 6 的 Uint8Array 泛型是 ArrayBufferLike，因此需要显式断言。
  if (v.buffer instanceof ArrayBuffer) return v as unknown as BufferSource
  return buf(v)
}

const B64URL_CODES = new Uint8Array(64)
for (let i = 0; i < B64URL.length; i += 1) B64URL_CODES[i] = B64URL.charCodeAt(i)

export function bytesToBase64Url(bytes: Uint8Array): string {
  const n = bytes.length
  // 大输入（如 48KB 密文）预分配字符码数组并分块 fromCharCode，减少字符串拼接开销；
  // 小输入（32B 密钥等）保留直接拼接的轻量路径。
  if (n >= 1024) {
    const codes = new Uint8Array(Math.floor((n * 4 + 2) / 3))
    let oi = 0
    let i = 0
    for (; i + 2 < n; i += 3) {
      const a = bytes[i]!
      const b = bytes[i + 1]!
      const c = bytes[i + 2]!
      codes[oi++] = B64URL_CODES[a >> 2]!
      codes[oi++] = B64URL_CODES[((a & 3) << 4) | (b >> 4)]!
      codes[oi++] = B64URL_CODES[((b & 15) << 2) | (c >> 6)]!
      codes[oi++] = B64URL_CODES[c & 63]!
    }
    const rem = n - i
    if (rem === 1) {
      const a = bytes[i]!
      codes[oi++] = B64URL_CODES[a >> 2]!
      codes[oi++] = B64URL_CODES[(a & 3) << 4]!
    } else if (rem === 2) {
      const a = bytes[i]!
      const b = bytes[i + 1]!
      codes[oi++] = B64URL_CODES[a >> 2]!
      codes[oi++] = B64URL_CODES[((a & 3) << 4) | (b >> 4)]!
      codes[oi++] = B64URL_CODES[(b & 15) << 2]!
    }
    let out = ''
    const CHUNK = 8192
    for (let j = 0; j < oi; j += CHUNK) {
      out += String.fromCharCode.apply(
        null,
        // SAFETY: subarray on a Uint8Array yields a Uint8Array view；String.fromCharCode
        // 按索引读取即可，TypeScript 只是把 Uint8Array 声明为不兼容 number[] 参数类型。
        codes.subarray(j, Math.min(oi, j + CHUNK)) as unknown as number[],
      )
    }
    return out
  }
  let out = ''
  for (let i = 0; i < n; i += 3) {
    const a = bytes[i]!
    const b = i + 1 < n ? bytes[i + 1]! : 0
    const c = i + 2 < n ? bytes[i + 2]! : 0
    out += B64URL[a >> 2]
    out += B64URL[((a & 3) << 4) | (b >> 4)]
    out += i + 1 < n ? B64URL[((b & 15) << 2) | (c >> 6)] : ''
    out += i + 2 < n ? B64URL[c & 63] : ''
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
