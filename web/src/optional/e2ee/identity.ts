// 用户身份密钥：X25519 长期密钥对 + 口令派生备份。
import { x25519 } from '@noble/curves/ed25519.js'
import { bytesToBase64Url, base64UrlToBytes, utf8Encode, concatBytes, buf } from '@/core/codec/bytes'

export interface IdentityKeyPair {
  privateKey: Uint8Array   // 32 字节，仅存本地
  publicKey: string        // base64url，32 字节，上传服务端
}

const PBKDF2_ITERATIONS = 310000

function webcrypto(): Crypto {
  if (typeof globalThis.crypto?.subtle === 'undefined') throw new Error('当前环境不支持 Web Crypto')
  return globalThis.crypto
}

export function generateIdentityKey(): IdentityKeyPair {
  const priv = x25519.utils.randomSecretKey()
  return { privateKey: priv, publicKey: bytesToBase64Url(x25519.getPublicKey(priv)) }
}

export function publicKeyOf(privateKey: Uint8Array): string {
  return bytesToBase64Url(x25519.getPublicKey(privateKey))
}

async function deriveBackupKey(passphrase: string, salt: Uint8Array): Promise<CryptoKey> {
  const subtle = webcrypto().subtle
  const base = await subtle.importKey('raw', buf(utf8Encode(passphrase)), 'PBKDF2', false, ['deriveKey'])
  return subtle.deriveKey(
    { name: 'PBKDF2', salt: buf(salt), iterations: PBKDF2_ITERATIONS, hash: 'SHA-256' },
    base,
    { name: 'AES-GCM', length: 256 },
    false,
    ['encrypt', 'decrypt'],
  )
}

// blob 布局：[ver=1][salt16][nonce12][ciphertext+tag]，base64url 编码。
export async function backupIdentity(privateKey: Uint8Array, passphrase: string): Promise<string> {
  if (!passphrase) throw new Error('恢复口令不能为空')
  const c = webcrypto()
  const salt = c.getRandomValues(new Uint8Array(16))
  const nonce = c.getRandomValues(new Uint8Array(12))
  const key = await deriveBackupKey(passphrase, salt)
  const ct = new Uint8Array(await c.subtle.encrypt({ name: 'AES-GCM', iv: buf(nonce) }, key, buf(privateKey)))
  return bytesToBase64Url(concatBytes(new Uint8Array([1]), salt, nonce, ct))
}

export async function restoreIdentity(blob: string, passphrase: string): Promise<Uint8Array> {
  const raw = base64UrlToBytes(blob)
  if (raw.length < 1 + 16 + 12 + 16 || raw[0] !== 1) throw new Error('备份格式无效')
  const salt = raw.subarray(1, 17)
  const nonce = raw.subarray(17, 29)
  const ct = raw.subarray(29)
  const key = await deriveBackupKey(passphrase, salt)
  return new Uint8Array(await webcrypto().subtle.decrypt({ name: 'AES-GCM', iv: buf(nonce) }, key, buf(ct)))
}
