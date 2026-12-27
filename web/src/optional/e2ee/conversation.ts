// 会话密钥：生成 + 基于 ECDH/HKDF 的逐成员包装与解包。
import { x25519 } from '@noble/curves/ed25519.js'
import { bytesToBase64Url, base64UrlToBytes, utf8Encode, concatBytes, buf } from '@/core/codec/bytes'

const HKDF_INFO = 'mc-e2ee-ck-wrap'

function webcrypto(): Crypto {
  if (typeof globalThis.crypto?.subtle === 'undefined') throw new Error('当前环境不支持 Web Crypto')
  return globalThis.crypto
}

export function generateConversationKey(): Uint8Array {
  return webcrypto().getRandomValues(new Uint8Array(32))
}

async function deriveWrapKey(shared: Uint8Array, convId: number): Promise<Uint8Array> {
  const subtle = webcrypto().subtle
  const base = await subtle.importKey('raw', buf(shared), 'HKDF', false, ['deriveBits'])
  const bits = await subtle.deriveBits(
    { name: 'HKDF', hash: 'SHA-256', salt: buf(utf8Encode(String(convId))), info: buf(utf8Encode(HKDF_INFO)) },
    base,
    256,
  )
  return new Uint8Array(bits)
}

// 用我的私钥与目标成员公钥做 ECDH，派生 wrapKey 后 AES-GCM 包装 CK。
// 返回 base64url(nonce12 || ciphertext+tag)，仅目标成员可解。
export async function wrapConversationKey(
  ck: Uint8Array, myPrivate: Uint8Array, peerPublicB64: string, convId: number,
): Promise<string> {
  const peerPub = base64UrlToBytes(peerPublicB64)
  const shared = x25519.getSharedSecret(myPrivate, peerPub)
  const wrapKey = await deriveWrapKey(shared, convId)
  const key = await webcrypto().subtle.importKey('raw', buf(wrapKey), { name: 'AES-GCM' }, false, ['encrypt'])
  const c = webcrypto()
  const nonce = c.getRandomValues(new Uint8Array(12))
  const ct = new Uint8Array(await c.subtle.encrypt({ name: 'AES-GCM', iv: buf(nonce) }, key, buf(ck)))
  return bytesToBase64Url(concatBytes(nonce, ct))
}

// 用我的私钥与包装方公钥做 ECDH，派生同一 wrapKey 解出 CK。
export async function unwrapConversationKey(
  blob: string, myPrivate: Uint8Array, senderPublicB64: string, convId: number,
): Promise<Uint8Array> {
  const raw = base64UrlToBytes(blob)
  if (raw.length < 12 + 16) throw new Error('会话密钥包装格式无效')
  const nonce = raw.subarray(0, 12)
  const ct = raw.subarray(12)
  const senderPub = base64UrlToBytes(senderPublicB64)
  const shared = x25519.getSharedSecret(myPrivate, senderPub)
  const wrapKey = await deriveWrapKey(shared, convId)
  const key = await webcrypto().subtle.importKey('raw', buf(wrapKey), { name: 'AES-GCM' }, false, ['decrypt'])
  return new Uint8Array(await webcrypto().subtle.decrypt({ name: 'AES-GCM', iv: buf(nonce) }, key, buf(ct)))
}
