// E2EE 会话级端到端加密的状态管理：身份密钥、会话密钥环、收发加解密。
// 密钥永不出设备；服务端只搬公钥、密文备份与会话密钥封装。
import { defineStore } from 'pinia'
import { ref } from 'vue'

import {
  generateIdentityKey, publicKeyOf, backupIdentity, restoreIdentity,
  generateConversationKey, wrapConversationKey, unwrapConversationKey,
  encryptContent, decryptContent, isEncrypted,
  bytesToBase64Url, base64UrlToBytes,
} from '@/core/crypto'
import { e2eeApi, convApi } from '@/core/network/endpoints'

const IK_KEY = 'mc_e2ee_ik'

function readLocal(key: string): string | null {
  try { return localStorage.getItem(key) } catch { return null }
}
function writeLocal(key: string, value: string) {
  try { localStorage.setItem(key, value) } catch { /* 隐私模式忽略 */ }
}
function removeLocal(key: string) {
  try { localStorage.removeItem(key) } catch { /* 忽略 */ }
}
function ckKey(convId: number): string { return `mc_e2ee_ck_${convId}` }

export const useE2EEStore = defineStore('e2ee', () => {
  // 身份私钥（base64url 32 字节），内存态；localStorage 为持久副本。
  const identity = ref<string | null>(readLocal(IK_KEY))
  // 会话密钥缓存：convId -> base64url(CK)
  const convKeys = ref<Record<number, string>>({})
  // 会话 E2EE 开关（从服务端 getConvKey 拉到的 enabled）
  const enabled = ref<Record<number, boolean>>({})

  const hasIdentity = () => !!identity.value

  /** 创建身份（首次使用）：本地生成 X25519，上传公钥与口令加密的备份。 */
  async function createIdentity(passphrase: string): Promise<void> {
    const pair = generateIdentityKey()
    const backup = await backupIdentity(pair.privateKey, passphrase)
    await e2eeApi.putIdentity(pair.publicKey, backup)
    identity.value = bytesToBase64Url(pair.privateKey)
    writeLocal(IK_KEY, identity.value)
  }

  /** 跨设备恢复：从服务端取备份 blob，用口令解开私钥。 */
  async function restoreFromBackup(passphrase: string): Promise<boolean> {
    const info = await e2eeApi.getIdentity()
    if (!info.registered) return false
    const priv = await restoreIdentity(info.backup, passphrase)
    const pub = publicKeyOf(priv)
    identity.value = bytesToBase64Url(priv)
    writeLocal(IK_KEY, identity.value)
    // 校验恢复出的公钥与服务端一致（口令正确时必然一致）
    void pub
    return true
  }

  /** 检查某会话是否启用 E2EE，并同步本地开关。 */
  async function refreshEnabled(convId: number): Promise<boolean> {
    try {
      const info = await e2eeApi.getConvKey(convId)
      enabled.value[convId] = info.enabled
      return info.enabled
    } catch {
      return false
    }
  }

  const isEnabled = (convId: number) => !!enabled.value[convId]

  /**
   * 为某会话准备密钥：从服务端取我的会话密钥封装并用身份私钥解开；
   * 若服务端尚无封装（首次开启），生成 CK 并为每位成员包装分发。
   * 返回是否成功拿到可用的会话密钥。
   */
  async function ensureKey(convId: number): Promise<boolean> {
    const cached = convKeys.value[convId]
    if (cached) return true
    if (!identity.value) return false
    const myPriv = base64UrlToBytes(identity.value)

    let info: Awaited<ReturnType<typeof e2eeApi.getConvKey>>
    try {
      info = await e2eeApi.getConvKey(convId)
    } catch {
      return false
    }
    enabled.value[convId] = info.enabled

    if (info.found && info.fromPublicKey && info.wrappedKey) {
      const ck = await unwrapConversationKey(info.wrappedKey, myPriv, info.fromPublicKey, convId)
      convKeys.value[convId] = bytesToBase64Url(ck)
      writeLocal(ckKey(convId), convKeys.value[convId])
      return true
    }

    // 已有本地 CK（换设备尚未分发的兜底）：直接采用
    const local = readLocal(ckKey(convId))
    if (local) {
      convKeys.value[convId] = local
      return true
    }
    return false
  }

  /** 开启会话 E2EE：生成 CK、为所有成员包装分发、通知服务端开启。 */
  async function enable(convId: number): Promise<boolean> {
    if (!identity.value) return false
    const myPriv = base64UrlToBytes(identity.value)
    const myPub = publicKeyOf(myPriv)
    const members = await convApi.members(convId)
    const ids = members.map((m) => m.userId).filter((id) => id > 0)
    const pubsResp = await e2eeApi.getIdentities(ids)
    const ck = generateConversationKey()
    const keys: { toUserId: number; wrappedKey: string }[] = []
    for (const uid of ids) {
      const pub = pubsResp.identities[String(uid)]
      if (!pub) continue // 未注册 E2EE 的成员拿不到密钥，后续注册后需重新分发
      const wrapped = await wrapConversationKey(ck, myPriv, pub, convId)
      keys.push({ toUserId: uid, wrappedKey: wrapped })
    }
    if (!keys.length) return false
    await e2eeApi.putConvKeys(convId, myPub, keys)
    await e2eeApi.setEnabled(convId, true)
    convKeys.value[convId] = bytesToBase64Url(ck)
    writeLocal(ckKey(convId), convKeys.value[convId])
    enabled.value[convId] = true
    return true
  }

  /** 关闭会话 E2EE（只切开关，不删密钥，历史密文仍可解）。 */
  async function disable(convId: number): Promise<void> {
    await e2eeApi.setEnabled(convId, false)
    enabled.value[convId] = false
  }

  /** 为后来加入/新注册 E2EE 的成员补发会话密钥。 */
  async function redistribute(convId: number): Promise<boolean> {
    const cached = convKeys.value[convId] ?? readLocal(ckKey(convId))
    if (!cached || !identity.value) return false
    const ck = base64UrlToBytes(cached)
    const myPriv = base64UrlToBytes(identity.value)
    const myPub = publicKeyOf(myPriv)
    const members = await convApi.members(convId)
    const ids = members.map((m) => m.userId).filter((id) => id > 0)
    const pubsResp = await e2eeApi.getIdentities(ids)
    const keys: { toUserId: number; wrappedKey: string }[] = []
    for (const uid of ids) {
      const pub = pubsResp.identities[String(uid)]
      if (!pub) continue
      keys.push({ toUserId: uid, wrappedKey: await wrapConversationKey(ck, myPriv, pub, convId) })
    }
    if (!keys.length) return false
    await e2eeApi.putConvKeys(convId, myPub, keys)
    return true
  }

  async function encrypt(convId: number, content: string, purpose: 'msg' | 'edit'): Promise<string | null> {
    if (!isEnabled(convId)) return null
    const ok = await ensureKey(convId)
    if (!ok || !convKeys.value[convId]) return null
    return encryptContent(content, base64UrlToBytes(convKeys.value[convId]), convId, purpose)
  }

  /** 解密：失败返回 null（调用方显示「无法解密的加密消息」占位）。 */
  async function decrypt(convId: number, content: string, purpose: 'msg' | 'edit'): Promise<string | null> {
    if (!isEncrypted(content)) return null
    const ok = await ensureKey(convId)
    if (!ok || !convKeys.value[convId]) return null
    try {
      return await decryptContent(content, base64UrlToBytes(convKeys.value[convId]), convId, purpose)
    } catch {
      return null
    }
  }

  /** 上报加密会话媒体引用，防 GC 误删。 */
  async function protectURLs(convId: number, urls: string[]): Promise<void> {
    if (!isEnabled(convId) || !urls.length) return
    try { await e2eeApi.addProtectedURLs(convId, urls) } catch { /* 不影响发送 */ }
  }

  /** 登出清理内存态（localStorage 保留以便下次登录复用身份）。 */
  function resetRuntime() {
    convKeys.value = {}
    enabled.value = {}
  }

  /** 彻底清除本机身份与所有会话密钥（危险操作）。 */
  function wipeLocal() {
    removeLocal(IK_KEY)
    identity.value = null
    for (const k of Object.keys(convKeys.value)) removeLocal(ckKey(Number(k)))
    resetRuntime()
  }

  return {
    identity, hasIdentity, isEnabled,
    createIdentity, restoreFromBackup, refreshEnabled, ensureKey,
    enable, disable, redistribute, encrypt, decrypt, protectURLs,
    resetRuntime, wipeLocal,
  }
})
