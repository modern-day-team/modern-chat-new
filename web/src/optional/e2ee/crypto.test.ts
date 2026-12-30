import { describe, it, expect, vi } from 'vitest'
import { bytesToBase64Url, base64UrlToBytes, utf8Encode, utf8Decode, concatBytes } from '@/core/codec/bytes'
import { generateIdentityKey, publicKeyOf, backupIdentity, restoreIdentity } from './identity'
import { generateConversationKey, wrapConversationKey, unwrapConversationKey } from './conversation'
import {
  encryptContent,
  decryptContent,
  decryptParsed,
  parseEnvelope,
  isEncrypted,
  envelopeKeyId,
  ENC_PREFIX,
  ENC2_PREFIX,
  clearCryptoKeyCache,
} from './message'

describe('encoding', () => {
  it('base64url 往返保留任意字节', () => {
    const bytes = new Uint8Array(256)
    for (let i = 0; i < 256; i++) bytes[i] = i
    expect(base64UrlToBytes(bytesToBase64Url(bytes))).toEqual(bytes)
  })

  it('大输入 base64url 往返正确且无填充/加号斜杠', () => {
    const bytes = crypto.getRandomValues(new Uint8Array(10_000))
    const encoded = bytesToBase64Url(bytes)
    expect(encoded).not.toMatch(/[+/=]/)
    expect(base64UrlToBytes(encoded)).toEqual(bytes)
  })

  it('拒绝非法 base64url 字符', () => {
    expect(() => base64UrlToBytes('abc+def/')).toThrow()
  })

  it('UTF-8 与 concat 正确', () => {
    const text = '端到端加密 🔐 hello'
    expect(utf8Decode(utf8Encode(text))).toBe(text)
    expect(Array.from(concatBytes(new Uint8Array([1, 2]), new Uint8Array([3])))).toEqual([1, 2, 3])
  })
})

describe('identity', () => {
  it('生成的公私钥匹配且为 32 字节', () => {
    const pair = generateIdentityKey()
    expect(pair.privateKey.length).toBe(32)
    expect(base64UrlToBytes(pair.publicKey).length).toBe(32)
    expect(publicKeyOf(pair.privateKey)).toBe(pair.publicKey)
  })

  it('备份经口令恢复还原私钥', async () => {
    const pair = generateIdentityKey()
    const blob = await backupIdentity(pair.privateKey, 'correct horse battery')
    expect(blob).not.toContain('+')
    expect(Array.from(await restoreIdentity(blob, 'correct horse battery'))).toEqual(
      Array.from(pair.privateKey),
    )
  })

  it('错误口令无法恢复', async () => {
    const pair = generateIdentityKey()
    const blob = await backupIdentity(pair.privateKey, 'right-pass')
    await expect(restoreIdentity(blob, 'wrong-pass')).rejects.toThrow()
  })
})

describe('conversation key', () => {
  it('成员 A 包装后成员 B 可解出同一会话密钥', async () => {
    const a = generateIdentityKey()
    const b = generateIdentityKey()
    const ck = generateConversationKey()
    const wrapped = await wrapConversationKey(ck, a.privateKey, b.publicKey, 42)
    const unwrapped = await unwrapConversationKey(wrapped, b.privateKey, a.publicKey, 42)
    expect(Array.from(unwrapped)).toEqual(Array.from(ck))
  })

  it('会话号不匹配则解不出', async () => {
    const a = generateIdentityKey()
    const b = generateIdentityKey()
    const ck = generateConversationKey()
    const wrapped = await wrapConversationKey(ck, a.privateKey, b.publicKey, 42)
    await expect(unwrapConversationKey(wrapped, b.privateKey, a.publicKey, 43)).rejects.toThrow()
  })
})

describe('message envelope', () => {
  it('密文往返还原明文且带 enc1. 前缀', async () => {
    const ck = generateConversationKey()
    const plain = '这是一条中文消息 with emoji 🎉'
    const enc = await encryptContent(plain, ck, 7, 'msg')
    expect(isEncrypted(enc)).toBe(true)
    expect(enc.startsWith(ENC_PREFIX)).toBe(true)
    expect(enc).not.toContain(plain)
    expect(await decryptContent(enc, ck, 7, 'msg')).toBe(plain)
  })

  it('会话号或用途不匹配则解密失败（AAD 绑定）', async () => {
    const ck = generateConversationKey()
    const enc = await encryptContent('secret', ck, 7, 'msg')
    await expect(decryptContent(enc, ck, 8, 'msg')).rejects.toThrow()
    await expect(decryptContent(enc, ck, 7, 'edit')).rejects.toThrow()
  })

  it('篡改密文会导致认证失败', async () => {
    const ck = generateConversationKey()
    const enc = await encryptContent('do not tamper', ck, 7, 'msg')
    const body = base64UrlToBytes(enc.slice(ENC_PREFIX.length))
    body[body.length - 1] = body[body.length - 1]! ^ 0xff
    const tampered = ENC_PREFIX + bytesToBase64Url(body)
    await expect(decryptContent(tampered, ck, 7, 'msg')).rejects.toThrow()
  })

  it('enc2 信封携带 keyId 且可正常加解密', async () => {
    const ck = generateConversationKey()
    const enc = await encryptContent('versioned secret', ck, 7, 'msg', 3)
    expect(enc.startsWith(ENC2_PREFIX)).toBe(true)
    expect(isEncrypted(enc)).toBe(true)
    expect(envelopeKeyId(enc)).toBe(3)
    expect(envelopeKeyId('enc1.AAAA')).toBeNull()
    expect(await decryptContent(enc, ck, 7, 'msg')).toBe('versioned secret')
    await expect(decryptContent(enc, ck, 8, 'msg')).rejects.toThrow()
    const raw = base64UrlToBytes(enc.slice(ENC2_PREFIX.length))
    raw[raw.length - 1] = raw[raw.length - 1]! ^ 0xff
    await expect(
      decryptContent(ENC2_PREFIX + bytesToBase64Url(raw), ck, 7, 'msg'),
    ).rejects.toThrow()
  })

  it('非信封内容被 isEncrypted 拒绝', () => {
    expect(isEncrypted('普通明文')).toBe(false)
    expect(isEncrypted(123)).toBe(false)
  })

  it('parseEnvelope 切出 nonce / 密文视图，decryptParsed 复用同一解析结果轮试候选密钥', async () => {
    const wrongKey = generateConversationKey()
    const rightKey = generateConversationKey()
    const enc = await encryptContent('reuse parsed envelope', rightKey, 7, 'edit', 5)
    const parsed = parseEnvelope(enc)
    expect(parsed.version).toBe(2)
    expect(parsed.keyId).toBe(5)
    await expect(decryptParsed(parsed, wrongKey, 7, 'edit')).rejects.toThrow()
    await expect(decryptParsed(parsed, rightKey, 7, 'edit')).resolves.toBe('reuse parsed envelope')
    // 长密文下 envelopeKeyId 只读头部，结果与完整解码一致
    const large = await encryptContent('a'.repeat(50_000), rightKey, 7, 'msg', 9)
    expect(envelopeKeyId(large)).toBe(9)
    expect(parseEnvelope(large).keyId).toBe(9)
  })

  it('同一会话密钥重复加解密复用已导入的 CryptoKey', async () => {
    clearCryptoKeyCache()
    const ck = generateConversationKey()
    const spy = vi.spyOn(globalThis.crypto.subtle, 'importKey')
    try {
      const enc = await encryptContent('a', ck, 7, 'msg')
      expect(await decryptContent(enc, ck, 7, 'msg')).toBe('a')
      await encryptContent('b', ck, 7, 'edit')
      expect(spy).toHaveBeenCalledTimes(1)
      clearCryptoKeyCache()
      await encryptContent('c', ck, 7, 'msg')
      expect(spy).toHaveBeenCalledTimes(2)
    } finally {
      spy.mockRestore()
      clearCryptoKeyCache()
    }
  })
})
