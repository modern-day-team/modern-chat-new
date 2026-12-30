// 消息正文信封：AES-256-GCM，UTF-8 明文，aad 绑定会话与用途。
import {
  bytesToBase64Url,
  base64UrlToBytes,
  utf8Encode,
  utf8Decode,
  concatBytes,
  buf,
  bufferSource,
} from '@/core/codec/bytes'
// 前缀常量与明文判定属内核：渲染层必须能独立判断密文而不加载本层，这里 re-export
// 保持既有调用方签名不变。
import { ENC_PREFIX, ENC2_PREFIX, isEncrypted } from '@/core/message/envelope'

export { ENC_PREFIX, ENC2_PREFIX, isEncrypted }
export type E2eePurpose = 'msg' | 'edit'

/** 信封解码结果：base64url 解码只做一次，候选密钥轮试时复用同一份 nonce / 密文视图。 */
export interface ParsedEnvelope {
  version: 1 | 2
  /** enc2. 的密钥版本；enc1. 为 null */
  keyId: number | null
  nonce: Uint8Array
  ciphertext: Uint8Array
}

const ENC1_MIN_BYTES = 1 + 12 + 16
const ENC2_HEADER_BYTES = 1 + 4
const ENC2_MIN_BYTES = ENC2_HEADER_BYTES + 12 + 16
// 33 字节最小 enc2 信封对应的 base64url 字符数（无填充）：少于它一定不是合法信封。
const ENC2_MIN_B64 = Math.ceil((ENC2_MIN_BYTES * 4) / 3)

/** enc2. 信封头读取 keyId（大端 4 字节）；enc1. 返回 null。 */
export function envelopeKeyId(envelope: string): number | null {
  if (!envelope.startsWith(ENC2_PREFIX)) return null
  const body = envelope.slice(ENC2_PREFIX.length)
  if (body.length < ENC2_MIN_B64 || body.length % 4 === 1) return null
  try {
    // 只解码前 8 个 base64url 字符（6 字节：version + keyId + 1 字节 nonce），
    // 不为读取 4 字节 keyId 把整条长密文（可达数十 KB）解码一遍；
    // 其余字节的合法性由后续 parseEnvelope / decryptContent 校验。
    const head = base64UrlToBytes(body.slice(0, 8))
    if (head.length < ENC2_HEADER_BYTES || head[0] !== 2) return null
    return new DataView(head.buffer, head.byteOffset + 1, 4).getUint32(0, false)
  } catch {
    return null
  }
}

/** 解析信封并切出 nonce / 密文视图；格式无效抛错。 */
export function parseEnvelope(envelope: string): ParsedEnvelope {
  if (!isEncrypted(envelope)) throw new Error('消息不是加密信封')
  const isV2 = envelope.startsWith(ENC2_PREFIX)
  const raw = base64UrlToBytes(envelope.slice(isV2 ? ENC2_PREFIX.length : ENC_PREFIX.length))
  if (isV2) {
    if (raw.length < ENC2_MIN_BYTES || raw[0] !== 2) throw new Error('加密信封格式无效')
    return {
      version: 2,
      keyId: new DataView(raw.buffer, raw.byteOffset + 1, 4).getUint32(0, false),
      nonce: raw.subarray(ENC2_HEADER_BYTES, ENC2_HEADER_BYTES + 12),
      ciphertext: raw.subarray(ENC2_HEADER_BYTES + 12),
    }
  }
  if (raw.length < ENC1_MIN_BYTES || raw[0] !== 1) throw new Error('加密信封格式无效')
  return {
    version: 1,
    keyId: null,
    nonce: raw.subarray(1, 13),
    ciphertext: raw.subarray(13),
  }
}

function webcrypto(): Crypto {
  if (typeof globalThis.crypto?.subtle === 'undefined') throw new Error('当前环境不支持 Web Crypto')
  return globalThis.crypto
}

// 会话密钥导入结果缓存：同一会话的每条消息都重新 importKey 属于重复的
// Web Crypto 异步开销；按 CK 缓存 Promise（并发首条也只导入一次），
// 有界淘汰避免长会话切换时无限增长。加解密共用同一份（同时授予两种用途）。
const ckCache = new Map<string, Promise<CryptoKey>>()
// 同一份 CK 字节数组（store 按会话缓存，身份稳定）直接命中的快路径，
// 免去每条消息都重新 base64url 编码计算缓存 key。
let ckByBytes = new WeakMap<Uint8Array, Promise<CryptoKey>>()
const CK_CACHE_MAX = 64

function importCk(ck: Uint8Array): Promise<CryptoKey> {
  const direct = ckByBytes.get(ck)
  if (direct) return direct
  const cacheKey = bytesToBase64Url(ck)
  let pending = ckCache.get(cacheKey)
  if (!pending) {
    pending = webcrypto().subtle.importKey('raw', buf(ck), { name: 'AES-GCM' }, false, [
      'encrypt',
      'decrypt',
    ])
    ckCache.set(cacheKey, pending)
    if (ckCache.size > CK_CACHE_MAX) {
      const oldest = ckCache.keys().next().value
      if (oldest !== undefined && oldest !== cacheKey) ckCache.delete(oldest)
    }
    pending.catch(() => {
      if (ckCache.get(cacheKey) === pending) ckCache.delete(cacheKey)
    })
  }
  ckByBytes.set(ck, pending)
  // 失败时同步清掉 WeakMap 映射，避免同一密钥字节数组永久命中 rejected Promise
  pending.catch(() => {
    if (ckByBytes.get(ck) === pending) ckByBytes.delete(ck)
  })
  return pending
}

// AAD 只需按「会话 + 用途」算一次（每条消息重复 utf8Encode 属于热路径浪费）。
const aadCache = new Map<string, Uint8Array>()
const AAD_CACHE_MAX = 256

function aadFor(convId: number, purpose: E2eePurpose): Uint8Array {
  const cacheKey = convId + '|' + purpose
  const cached = aadCache.get(cacheKey)
  if (cached) return cached
  const bytes = utf8Encode('mc-e2ee|' + convId + '|' + purpose)
  aadCache.set(cacheKey, bytes)
  if (aadCache.size > AAD_CACHE_MAX) {
    const oldest = aadCache.keys().next().value
    if (oldest !== undefined && oldest !== cacheKey) aadCache.delete(oldest)
  }
  return bytes
}

/** 清空已导入的会话密钥与 AAD 缓存（登出/擦除本机密钥时调用）。 */
export function clearCryptoKeyCache(): void {
  ckCache.clear()
  ckByBytes = new WeakMap()
  aadCache.clear()
}

// 信封：
// - enc1. + base64url([ver=1][nonce12][ciphertext+tag])
// - enc2. + base64url([ver=2][keyId 4 字节大端][nonce12][ciphertext+tag])
export async function encryptContent(
  plain: string,
  ck: Uint8Array,
  convId: number,
  purpose: E2eePurpose,
  keyId?: number,
): Promise<string> {
  const key = await importCk(ck)
  const c = webcrypto()
  const nonce = c.getRandomValues(new Uint8Array(12))
  const ct = new Uint8Array(
    await c.subtle.encrypt(
      {
        name: 'AES-GCM',
        iv: bufferSource(nonce),
        additionalData: bufferSource(aadFor(convId, purpose)),
      },
      key,
      bufferSource(utf8Encode(plain)),
    ),
  )
  if (keyId !== undefined && keyId > 0) {
    const id = new Uint8Array(4)
    new DataView(id.buffer).setUint32(0, keyId >>> 0, false)
    return ENC2_PREFIX + bytesToBase64Url(concatBytes(new Uint8Array([2]), id, nonce, ct))
  }
  return ENC_PREFIX + bytesToBase64Url(concatBytes(new Uint8Array([1]), nonce, ct))
}

/** 用已解析信封 + 候选 CK 解密；同一信封轮试多个历史密钥时不再重复 base64url 解码。 */
export async function decryptParsed(
  parsed: ParsedEnvelope,
  ck: Uint8Array,
  convId: number,
  purpose: E2eePurpose,
): Promise<string> {
  const key = await importCk(ck)
  const plain = await webcrypto().subtle.decrypt(
    {
      name: 'AES-GCM',
      iv: bufferSource(parsed.nonce),
      additionalData: bufferSource(aadFor(convId, purpose)),
    },
    key,
    bufferSource(parsed.ciphertext),
  )
  return utf8Decode(new Uint8Array(plain))
}

export async function decryptContent(
  envelope: string,
  ck: Uint8Array,
  convId: number,
  purpose: E2eePurpose,
): Promise<string> {
  return decryptParsed(parseEnvelope(envelope), ck, convId, purpose)
}
