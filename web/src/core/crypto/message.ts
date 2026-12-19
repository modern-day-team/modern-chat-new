// 消息正文信封：AES-256-GCM，UTF-8 明文，aad 绑定会话与用途。
import { bytesToBase64Url, base64UrlToBytes, utf8Encode, utf8Decode, concatBytes, buf } from './encoding'

export const ENC_PREFIX = 'enc1.'
export type E2eePurpose = 'msg' | 'edit'

export function isEncrypted(content: unknown): content is string {
  return typeof content === 'string' && content.startsWith(ENC_PREFIX)
}

function webcrypto(): Crypto {
  if (typeof globalThis.crypto?.subtle === 'undefined') throw new Error('当前环境不支持 Web Crypto')
  return globalThis.crypto
}

const ckCache = new Map<string, Promise<CryptoKey>>()
const CK_CACHE_MAX = 8

function importCk(ck: Uint8Array, usages: KeyUsage[]): Promise<CryptoKey> {
  const cacheKey = usages.join(',') + '|' + bytesToBase64Url(ck)
  const cached = ckCache.get(cacheKey)
  if (cached) return cached
  const pending = webcrypto().subtle.importKey('raw', buf(ck), { name: 'AES-GCM' }, false, usages)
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

function aadFor(convId: number, purpose: E2eePurpose): Uint8Array {
  return utf8Encode('mc-e2ee|' + convId + '|' + purpose)
}

// 信封 = 'enc1.' + base64url([ver=1][nonce12][ciphertext+tag])。
export async function encryptContent(
  plain: string, ck: Uint8Array, convId: number, purpose: E2eePurpose,
): Promise<string> {
  const key = await importCk(ck, ['encrypt'])
  const c = webcrypto()
  const nonce = c.getRandomValues(new Uint8Array(12))
  const ct = new Uint8Array(await c.subtle.encrypt(
    { name: 'AES-GCM', iv: buf(nonce), additionalData: buf(aadFor(convId, purpose)) },
    key, buf(utf8Encode(plain)),
  ))
  return ENC_PREFIX + bytesToBase64Url(concatBytes(new Uint8Array([1]), nonce, ct))
}

export async function decryptContent(
  envelope: string, ck: Uint8Array, convId: number, purpose: E2eePurpose,
): Promise<string> {
  if (!isEncrypted(envelope)) throw new Error('消息不是加密信封')
  const raw = base64UrlToBytes(envelope.slice(ENC_PREFIX.length))
  if (raw.length < 1 + 12 + 16 || raw[0] !== 1) throw new Error('加密信封格式无效')
  const nonce = raw.subarray(1, 13)
  const ct = raw.subarray(13)
  const key = await importCk(ck, ['decrypt'])
  const plain = await webcrypto().subtle.decrypt(
    { name: 'AES-GCM', iv: buf(nonce), additionalData: buf(aadFor(convId, purpose)) },
    key, buf(ct),
  )
  return utf8Decode(new Uint8Array(plain))
}
