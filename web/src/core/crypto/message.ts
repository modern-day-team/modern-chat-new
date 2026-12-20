// 消息正文信封：AES-256-GCM，UTF-8 明文，aad 绑定会话与用途。
import {
  bytesToBase64Url,
  base64UrlToBytes,
  utf8Encode,
  utf8Decode,
  concatBytes,
  buf,
  bufferSource,
} from './encoding'

export const ENC_PREFIX = 'enc1.'
export type E2eePurpose = 'msg' | 'edit'

export function isEncrypted(content: unknown): content is string {
  return typeof content === 'string' && content.startsWith(ENC_PREFIX)
}

function webcrypto(): Crypto {
  if (typeof globalThis.crypto?.subtle === 'undefined') throw new Error('当前环境不支持 Web Crypto')
  return globalThis.crypto
}

// 会话密钥导入结果缓存：同一会话的每条消息都重新 importKey 属于重复的
// Web Crypto 异步开销；按 CK 缓存 Promise（并发首条也只导入一次），
// 有界淘汰避免长会话切换时无限增长。加解密共用同一份（同时授予两种用途）。
const ckCache = new Map<string, Promise<CryptoKey>>()
const CK_CACHE_MAX = 64

function importCk(ck: Uint8Array): Promise<CryptoKey> {
  const cacheKey = bytesToBase64Url(ck)
  const cached = ckCache.get(cacheKey)
  if (cached) return cached
  const pending = webcrypto().subtle.importKey('raw', buf(ck), { name: 'AES-GCM' }, false, [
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
  return pending
}

/** 清空已导入的会话密钥缓存（登出/擦除本机密钥时调用）。 */
export function clearCryptoKeyCache(): void {
  ckCache.clear()
}

function aadFor(convId: number, purpose: E2eePurpose): Uint8Array {
  return utf8Encode('mc-e2ee|' + convId + '|' + purpose)
}

// 信封 = 'enc1.' + base64url([ver=1][nonce12][ciphertext+tag])。
export async function encryptContent(
  plain: string,
  ck: Uint8Array,
  convId: number,
  purpose: E2eePurpose,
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
  return ENC_PREFIX + bytesToBase64Url(concatBytes(new Uint8Array([1]), nonce, ct))
}

export async function decryptContent(
  envelope: string,
  ck: Uint8Array,
  convId: number,
  purpose: E2eePurpose,
): Promise<string> {
  if (!isEncrypted(envelope)) throw new Error('消息不是加密信封')
  const raw = base64UrlToBytes(envelope.slice(ENC_PREFIX.length))
  if (raw.length < 1 + 12 + 16 || raw[0] !== 1) throw new Error('加密信封格式无效')
  const nonce = raw.subarray(1, 13)
  const ct = raw.subarray(13)
  const key = await importCk(ck)
  const plain = await webcrypto().subtle.decrypt(
    {
      name: 'AES-GCM',
      iv: bufferSource(nonce),
      additionalData: bufferSource(aadFor(convId, purpose)),
    },
    key,
    bufferSource(ct),
  )
  return utf8Decode(new Uint8Array(plain))
}
