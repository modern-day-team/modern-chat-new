// E2EE 会话级端到端加密的状态管理：身份密钥、会话密钥环、收发加解密。
// 服务端只搬公钥、密文备份与会话密钥封装；本机私钥以口令加密 blob 存 IndexedDB，
// 明文私钥只在解锁后的内存中存在，不再明文写入 localStorage。
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'

import { bytesToBase64Url, base64UrlToBytes } from '@/core/codec/bytes'
import {
  clearCryptoKeyCache,
  decryptParsed,
  encryptContent,
  isEncrypted,
  parseEnvelope,
  type ParsedEnvelope,
} from '@/optional/e2ee/message'
import { e2eeApi, convApi } from '@/core/network/endpoints'
import { useAuthStore } from './auth'

/** 从明文内容中提取站内上传 URL（加密后服务端无法抽取，用于 GC 保护集上报）。 */
export function extractUploadRefs(content: string): string[] {
  const matches = content.match(/\/uploads\/[A-Za-z0-9._~%/-]+/g)
  return matches ? [...new Set(matches)] : []
}

const IDB_NAME = 'modernchat-e2ee'
const IDB_STORE = 'identity'

type IdentityCrypto = typeof import('@/optional/e2ee/identity')
type ConversationCrypto = typeof import('@/optional/e2ee/conversation')
type ConvKeyInfo = Awaited<ReturnType<typeof e2eeApi.getConvKey>>

let identityCryptoPromise: Promise<IdentityCrypto> | null = null
let conversationCryptoPromise: Promise<ConversationCrypto> | null = null

function loadIdentityCrypto(): Promise<IdentityCrypto> {
  return (identityCryptoPromise ??= import('@/optional/e2ee/identity'))
}

function loadConversationCrypto(): Promise<ConversationCrypto> {
  return (conversationCryptoPromise ??= import('@/optional/e2ee/conversation'))
}

interface LocalIdentityRecord {
  id: string
  blob: string
  publicKey: string
  updatedAt: number
}

// 旧版曾把明文身份私钥与会话密钥写在 localStorage；启动时仍支持把旧身份迁移到
// 当前账号的 IndexedDB 记录，登出/擦除时一并清理。
export const LEGACY_IK_KEY = 'mc_e2ee_ik'
const LEGACY_CK_PREFIX = 'mc_e2ee_ck_'

function readLegacyIdentity(): string | null {
  try {
    return localStorage.getItem(LEGACY_IK_KEY)
  } catch {
    return null
  }
}

function removeLegacyIdentity(): void {
  try {
    localStorage.removeItem(LEGACY_IK_KEY)
  } catch {
    /* 忽略 */
  }
}

function clearLegacyLocalKeys(): void {
  try {
    const keys: string[] = []
    for (let i = 0; i < localStorage.length; i += 1) {
      const key = localStorage.key(i)
      if (key && (key === LEGACY_IK_KEY || key.startsWith(LEGACY_CK_PREFIX))) keys.push(key)
    }
    for (const key of keys) localStorage.removeItem(key)
  } catch {
    /* 隐私模式忽略 */
  }
}

// IndexedDB 只存加密后的身份 blob 与对应公钥；公钥用于解锁后校验，不是秘密。
function openIdentityDB(): Promise<IDBDatabase | null> {
  if (typeof indexedDB === 'undefined') return Promise.resolve(null)
  return new Promise((resolve, reject) => {
    const req = indexedDB.open(IDB_NAME, 1)
    req.onupgradeneeded = () => {
      const db = req.result
      if (!db.objectStoreNames.contains(IDB_STORE))
        db.createObjectStore(IDB_STORE, { keyPath: 'id' })
    }
    req.onsuccess = () => resolve(req.result)
    req.onerror = () => reject(req.error)
  })
}

async function loadLocalIdentity(id: string): Promise<LocalIdentityRecord | null> {
  const db = await openIdentityDB()
  if (!db) return null
  return new Promise((resolve, reject) => {
    const tx = db.transaction(IDB_STORE, 'readonly')
    const req = tx.objectStore(IDB_STORE).get(id)
    req.onsuccess = () => {
      const row = req.result as LocalIdentityRecord | undefined
      resolve(row ?? null)
      db.close()
    }
    req.onerror = () => {
      reject(req.error)
      db.close()
    }
  })
}

async function saveLocalIdentity(id: string, blob: string, publicKey: string): Promise<void> {
  const db = await openIdentityDB()
  if (!db) return
  const row: LocalIdentityRecord = { id, blob, publicKey, updatedAt: Date.now() }
  await new Promise<void>((resolve, reject) => {
    const tx = db.transaction(IDB_STORE, 'readwrite')
    tx.objectStore(IDB_STORE).put(row)
    tx.oncomplete = () => {
      db.close()
      resolve()
    }
    tx.onerror = () => {
      db.close()
      reject(tx.error)
    }
  })
}

async function deleteLocalIdentity(id: string): Promise<void> {
  const db = await openIdentityDB()
  if (!db) return
  await new Promise<void>((resolve, reject) => {
    const tx = db.transaction(IDB_STORE, 'readwrite')
    tx.objectStore(IDB_STORE).delete(id)
    tx.oncomplete = () => {
      db.close()
      resolve()
    }
    tx.onerror = () => {
      db.close()
      reject(tx.error)
    }
  })
}

export const useE2EEStore = defineStore('e2ee', () => {
  const auth = useAuthStore()
  // 身份 blob 按账号隔离，避免同浏览器多账号共用/覆盖同一份身份密钥。
  function identityId(): string {
    return `u:${auth.user?.id ?? 0}`
  }
  // 明文私钥（base64url 32 字节）只在本 store 内存中；刷新页面需重新解锁。
  const identity = ref<string | null>(null)
  // 会话当前密钥缓存：convId -> base64url(CK)（当前版本）
  const convKeys = ref<Record<number, string>>({})
  // 已解码的会话当前密钥字节缓存：每条消息加解密不再重复 base64url 解码。
  const convKeyBytes = new Map<number, Uint8Array>()
  // 会话当前密钥版本号（enc2. 信封写入 keyId）
  const convKeyIds = new Map<number, number>()
  // 会话全部密钥版本：convId -> (keyId -> CK 字节)，用于按 enc2. keyId 解密历史
  const convKeyRing = new Map<number, Map<number, Uint8Array>>()
  // 旧版逐成员包装 CK 回退：托管 CK 与旧密文 CK 不同时，解密失败后尝试旧 CK。
  const convLegacyKeys = new Map<number, Uint8Array>()
  // 每会话密钥版本：rememberKey/forgetKey 时递增，用于丢弃在途的旧 CK 回退挂载，
  // 避免登出/开关变化后旧 CK 被写回缓存。
  const keyVersions = new Map<number, number>()
  // 解密候选密钥列表缓存：convId -> (enc2 keyId | null -> 候选 CK 字节)。
  // 同一会话 30-100 条密文逐条解密时不再重复排序 keyRing、构造去重 Set；
  // 任何密钥变更（rememberKeyVersion / forgetKey / 旧 CK 回退挂载）都会清掉该会话缓存。
  const candidateCache = new Map<number, Map<number | null, Uint8Array[]>>()
  function clearCandidateCache(convId: number): void {
    candidateCache.delete(convId)
  }
  function bumpKeyVersion(convId: number): void {
    keyVersions.set(convId, (keyVersions.get(convId) ?? 0) + 1)
  }
  function rememberKeyVersion(convId: number, keyId: number, bytes: Uint8Array): void {
    let ring = convKeyRing.get(convId)
    if (!ring) {
      ring = new Map()
      convKeyRing.set(convId, ring)
    }
    ring.set(keyId, bytes)
    clearCandidateCache(convId)
  }
  function rememberKey(convId: number, b64: string, keyId = 1): void {
    bumpKeyVersion(convId)
    const bytes = base64UrlToBytes(b64)
    convKeys.value[convId] = b64
    convKeyBytes.set(convId, bytes)
    convKeyIds.set(convId, keyId > 0 ? keyId : 1)
    rememberKeyVersion(convId, keyId > 0 ? keyId : 1, bytes)
  }
  function ingestKeyInfo(convId: number, info: ConvKeyInfo): void {
    for (const item of info.keys ?? []) {
      if (!item || !(item.keyId > 0) || !item.key) continue
      try {
        rememberKeyVersion(convId, item.keyId, base64UrlToBytes(item.key))
      } catch {
        // 单条损坏的版本密钥忽略
      }
    }
    if (info.key) {
      const currentId = info.keyId && info.keyId > 0 ? info.keyId : 1
      rememberKey(convId, info.key, currentId)
    }
  }
  function forgetKey(convId: number): void {
    bumpKeyVersion(convId)
    delete convKeys.value[convId]
    convKeyBytes.delete(convId)
    convKeyIds.delete(convId)
    convKeyRing.delete(convId)
    convLegacyKeys.delete(convId)
    clearCandidateCache(convId)
  }

  /** 尝试用身份私钥解开旧版 wrappedKey，作为历史密文解密回退（不用于新消息加密）。 */
  async function attachLegacyKey(convId: number, info: ConvKeyInfo, epoch: number): Promise<void> {
    if (!info.found || !info.fromPublicKey || !info.wrappedKey || !identity.value) return
    // 该会话已挂载旧 CK（TTL 内重复 refreshEnabled 不重复做 X25519 ECDH）
    if (convLegacyKeys.has(convId)) return
    const version = keyVersions.get(convId) ?? 0
    try {
      const myPriv = base64UrlToBytes(identity.value)
      const { unwrapConversationKey } = await loadConversationCrypto()
      const ck = await unwrapConversationKey(info.wrappedKey, myPriv, info.fromPublicKey, convId)
      // 在途期间登出（epoch 变化）或该会话密钥被清理/替换（版本变化）时丢弃结果
      if (epoch !== runtimeEpoch || version !== (keyVersions.get(convId) ?? 0)) return
      const b64 = bytesToBase64Url(ck)
      if (info.key && b64 === info.key) return
      convLegacyKeys.set(convId, ck)
      clearCandidateCache(convId)
    } catch {
      // 旧封装损坏/身份不匹配：忽略回退，不影响托管密钥使用
    }
  }
  function keyBytesFor(convId: number): Uint8Array | null {
    const cached = convKeyBytes.get(convId)
    if (cached) return cached
    const b64 = convKeys.value[convId]
    if (!b64) return null
    const bytes = base64UrlToBytes(b64)
    convKeyBytes.set(convId, bytes)
    return bytes
  }
  // 同一会话的取钥请求合并：打开含 30–100 条密文历史的会话时，
  // mergeServerPage 会逐条触发 decrypt，旧实现会并发发出同样数量的
  // getConvKey 请求。in-flight 只保留到 Promise 落定，失败也允许下一条重试。
  const keyFlights = new Map<number, Promise<boolean>>()
  // 同一会话的会话信息（开关 + 密钥）请求合并：openConversation 的 refreshEnabled
  // 与随后解密触发的 ensureKey 共用一次 GET，不再重复拉取。
  const infoFlights = new Map<number, Promise<ConvKeyInfo>>()
  // 开关刷新时间戳：已缓存密钥时短 TTL 内重复打开会话不再拉接口。
  const enabledCheckedAt = new Map<number, number>()
  const ENABLED_REFRESH_TTL = 30_000
  // 登出/擦除时递增，丢弃仍在途的取钥结果，避免旧账号的会话密钥在
  // 重新登录后回填到同一 convId 的内存缓存。
  let runtimeEpoch = 0
  // 当前账号运行时；resetRuntime 会中止在途解密及排队重试。
  let runtimeAbort = new AbortController()
  // 有界重试：保留约 1.45 秒的密钥就绪窗口，但最多 5 次尝试且可随时取消。
  const DECRYPT_RETRY_DELAYS = [100, 250, 450, 650]
  // 限制同时进行的密钥读取/解密，避免大量消息或重复事件堆积任务。
  const MAX_ACTIVE_DECRYPTS = 16
  const MAX_DECRYPT_QUEUE = 1024
  let activeDecrypts = 0
  type DecryptPriority = 'realtime' | 'history'
  // 双优先级队列：实时新消息优先于历史分页/缓存回填，避免历史解密占用全部槽位时
  // 新消息长时间停在「正在解密…」。
  const decryptQueueHigh: Array<() => void> = []
  const decryptQueueLow: Array<() => void> = []
  const queueLength = () => decryptQueueHigh.length + decryptQueueLow.length
  // 会话 E2EE 开关（从服务端 getConvKey / e2ee_state 帧同步）
  const enabled = ref<Record<number, boolean>>({})
  // 管理端全局开关（/api/site 轮询同步）；关闭后所有会话按明文收发，但已缓存密钥仍可用于解密历史。
  const globalEnabled = ref(true)
  function setGlobalEnabled(next: boolean): void {
    const value = next !== false
    if (value === globalEnabled.value) return
    globalEnabled.value = value
    enabledCheckedAt.clear()
  }

  const hasIdentity = computed(() => !!identity.value)

  /** 本机当前账号是否已有加密身份 blob（含待迁移的旧版 localStorage 明文副本）。 */
  async function hasLocalIdentity(): Promise<boolean> {
    if ((await loadLocalIdentity(identityId())) !== null) return true
    return readLegacyIdentity() !== null
  }

  /** @deprecated 兼容旧版 X25519 身份路径（UI 已下线），新功能请使用托管会话密钥。 */
  /** 创建身份（首次使用）：本地生成 X25519，上传公钥与口令加密的备份。 */
  async function createIdentity(passphrase: string): Promise<void> {
    // 服务端已注册过身份时不得覆盖公钥/备份：旧公钥包装的会话密钥将永久不可解
    const existing = await e2eeApi.getIdentity()
    if (existing.registered) {
      throw new Error('该账号已注册加密身份，请使用恢复口令恢复')
    }
    const { generateIdentityKey, backupIdentity } = await loadIdentityCrypto()
    const pair = generateIdentityKey()
    const backup = await backupIdentity(pair.privateKey, passphrase)
    await e2eeApi.putIdentity(pair.publicKey, backup)
    await saveLocalIdentity(identityId(), backup, pair.publicKey)
    identity.value = bytesToBase64Url(pair.privateKey)
  }

  /** @deprecated 兼容旧版 X25519 身份路径（UI 已下线）。 */
  /** 跨设备恢复：从服务端取备份 blob，用口令解开私钥并校验服务端公钥。 */
  async function restoreFromBackup(passphrase: string): Promise<boolean> {
    const { restoreIdentity, publicKeyOf } = await loadIdentityCrypto()
    const info = await e2eeApi.getIdentity()
    if (!info.registered) return false
    const priv = await restoreIdentity(info.backup, passphrase)
    const pub = publicKeyOf(priv)
    if (info.publicKey && pub !== info.publicKey) {
      throw new Error('恢复的加密身份与服务端公钥不一致')
    }
    await saveLocalIdentity(identityId(), info.backup, pub)
    identity.value = bytesToBase64Url(priv)
    return true
  }

  /** @deprecated 兼容旧版 X25519 身份路径（UI 已下线）。 */
  /**
   * 解锁本机当前账号的加密身份 blob；解锁后公钥必须匹配记录值。
   * 旧版全局 localStorage 明文副本不再读取，避免跨账号复用；登出/擦除时统一清理。
   */
  async function unlockLocal(passphrase: string): Promise<boolean> {
    const { restoreIdentity, publicKeyOf, backupIdentity } = await loadIdentityCrypto()
    const record = await loadLocalIdentity(identityId())
    if (record) {
      const priv = await restoreIdentity(record.blob, passphrase)
      if (publicKeyOf(priv) !== record.publicKey) {
        throw new Error('本机加密身份校验失败')
      }
      identity.value = bytesToBase64Url(priv)
      return true
    }
    // 旧版全局 localStorage 明文身份：迁移到当前账号的口令加密 blob 并清理明文
    const legacy = readLegacyIdentity()
    if (!legacy) return false
    const priv = base64UrlToBytes(legacy)
    const pub = publicKeyOf(priv)
    // 迁移前校验服务端已注册公钥：避免把其他账号残留的旧身份误绑到当前账号；
    // 服务端已注册但公钥为空属于异常状态，同样拒绝迁移。
    const info = await e2eeApi.getIdentity()
    if (info.registered && info.publicKey !== pub) {
      throw new Error('旧身份与服务端已注册公钥不一致')
    }
    const backup = await backupIdentity(priv, passphrase)
    await saveLocalIdentity(identityId(), backup, pub)
    removeLegacyIdentity()
    identity.value = legacy
    return true
  }

  /** 会话信息（开关 + 托管/兼容密钥）请求合并，同会话并发只发一次。 */
  function fetchConvInfo(convId: number): Promise<ConvKeyInfo> {
    const existing = infoFlights.get(convId)
    if (existing) return existing
    const flight = e2eeApi.getConvKey(convId)
    infoFlights.set(convId, flight)
    const cleanup = () => {
      if (infoFlights.get(convId) === flight) infoFlights.delete(convId)
    }
    void flight.then(cleanup, cleanup)
    return flight
  }

  /** 检查某会话是否启用 E2EE，并同步本地开关。 */
  async function refreshEnabled(convId: number): Promise<boolean> {
    // 已缓存密钥且刚刚同步过开关：短 TTL 内直接复用，避免每次打开会话都发请求
    if (
      enabled.value[convId] !== undefined &&
      convKeys.value[convId] &&
      Date.now() - (enabledCheckedAt.get(convId) ?? 0) < ENABLED_REFRESH_TTL
    ) {
      return enabled.value[convId]
    }
    const epoch = runtimeEpoch
    try {
      const info = await fetchConvInfo(convId)
      if (epoch !== runtimeEpoch) return false
      enabled.value[convId] = info.enabled
      enabledCheckedAt.set(convId, Date.now())
      // 托管密钥顺手写入缓存：随后解密/发送无需再请求一次 getConvKey。
      // 没有托管密钥但存在旧 wrappedKey 时，后续 ensureKey 的 loadKey 兼容路径会
      // 直接用 wrappedKey 解出 CK 作为主密钥，无需在此挂载回退。
      if (info.key) {
        ingestKeyInfo(convId, info)
        await attachLegacyKey(convId, info, epoch)
      }
      return info.enabled
    } catch {
      return false
    }
  }

  /** 服务端广播 e2ee_state 后就地同步开关，不重新拉接口。 */
  function applyRemoteState(convId: number, stateEnabled: boolean): void {
    enabled.value[convId] = stateEnabled
    enabledCheckedAt.set(convId, Date.now())
    // 开关变化后旧密钥可能已被轮换（重新开启时服务端会删除旧 CK）：强制下次重取。
    forgetKey(convId)
  }

  const isEnabled = (convId: number) => globalEnabled.value && !!enabled.value[convId]

  /**
   * 为某会话准备密钥：从服务端取我的会话密钥封装并用身份私钥解开；
   * 若服务端尚无封装（首次开启），生成 CK 并为每位成员包装分发。
   * 返回是否成功拿到可用的会话密钥。
   */
  async function loadKey(convId: number): Promise<boolean> {
    const epoch = runtimeEpoch

    let info: ConvKeyInfo
    try {
      info = await fetchConvInfo(convId)
    } catch {
      return false
    }
    if (epoch !== runtimeEpoch) return false
    enabled.value[convId] = info.enabled

    // 方案 A：服务端托管会话密钥，直接下发明文 CK。
    // 任意已登录设备都能取回同一把密钥，退出重登 / 换新设备 / 多设备登录都不会丢密钥，
    // 也不再要求本地身份与解锁口令。
    if (info.key) {
      ingestKeyInfo(convId, info)
      await attachLegacyKey(convId, info, epoch)
      return true
    }

    // 兼容旧路径：成员之间用身份公钥封装的会话密钥
    if (info.found && info.fromPublicKey && info.wrappedKey && identity.value) {
      try {
        const myPriv = base64UrlToBytes(identity.value)
        const { unwrapConversationKey } = await loadConversationCrypto()
        const ck = await unwrapConversationKey(info.wrappedKey, myPriv, info.fromPublicKey, convId)
        if (epoch !== runtimeEpoch) return false
        rememberKey(convId, bytesToBase64Url(ck))
        return true
      } catch {
        // 密钥封装损坏 / 身份不匹配：不要抛出未处理 rejection，调用方按
        // 「暂时无法解密」占位；下次打开会话仍可重试。
        return false
      }
    }

    return false
  }

  function ensureKey(convId: number): Promise<boolean> {
    if (convKeys.value[convId]) return Promise.resolve(true)
    const inflight = keyFlights.get(convId)
    if (inflight) return inflight
    const flight = loadKey(convId)
    keyFlights.set(convId, flight)
    const cleanup = () => {
      // 只清理自己：极端情况下登出/重登后同 key 已经有新的 flight。
      if (keyFlights.get(convId) === flight) keyFlights.delete(convId)
    }
    void flight.then(cleanup, cleanup)
    return flight
  }

  /** @deprecated 兼容旧版逐成员包装路径；托管模式下直接 setEnabled 即可。 */
  /** 开启会话 E2EE：生成 CK、为所有成员包装分发、通知服务端开启。 */
  async function enable(convId: number): Promise<boolean> {
    if (!identity.value) return false
    const epoch = runtimeEpoch
    const [{ publicKeyOf }, { generateConversationKey, wrapConversationKey }] = await Promise.all([
      loadIdentityCrypto(),
      loadConversationCrypto(),
    ])
    if (epoch !== runtimeEpoch || !identity.value) return false
    const myPriv = base64UrlToBytes(identity.value)
    const myPub = publicKeyOf(myPriv)
    const members = await convApi.members(convId)
    if (epoch !== runtimeEpoch) return false
    const ids = members.map((m) => m.userId).filter((id) => id > 0)
    const pubsResp = await e2eeApi.getIdentities(ids)
    if (epoch !== runtimeEpoch) return false
    const ck = generateConversationKey()
    const keys: { toUserId: number; wrappedKey: string }[] = []
    for (const uid of ids) {
      const pub = pubsResp.identities[String(uid)]
      if (!pub) continue // 未注册 E2EE 的成员拿不到密钥，后续注册后需重新分发
      const wrapped = await wrapConversationKey(ck, myPriv, pub, convId)
      keys.push({ toUserId: uid, wrappedKey: wrapped })
    }
    if (!keys.length) return false
    if (epoch !== runtimeEpoch) return false
    await e2eeApi.putConvKeys(convId, myPub, keys)
    if (epoch !== runtimeEpoch) return false
    await e2eeApi.setEnabled(convId, true)
    if (epoch !== runtimeEpoch) return false
    rememberKey(convId, bytesToBase64Url(ck))
    enabled.value[convId] = true
    return true
  }

  /** 关闭会话 E2EE（只切开关，不删密钥，历史密文仍可解；服务端限群主/管理员）。 */
  async function disable(convId: number): Promise<void> {
    await e2eeApi.setEnabled(convId, false)
    enabled.value[convId] = false
  }

  /** @deprecated 兼容旧版逐成员包装路径；托管模式下新成员自动取回 CK。 */
  /** 为后来加入/新注册 E2EE 的成员补发会话密钥。 */
  async function redistribute(convId: number): Promise<boolean> {
    const cached = convKeys.value[convId]
    if (!cached || !identity.value) return false
    const [{ publicKeyOf }, { wrapConversationKey }] = await Promise.all([
      loadIdentityCrypto(),
      loadConversationCrypto(),
    ])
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

  async function encrypt(
    convId: number,
    content: string,
    purpose: 'msg' | 'edit',
  ): Promise<string | null> {
    if (!isEnabled(convId)) return null
    const ok = await ensureKey(convId)
    const ck = ok ? keyBytesFor(convId) : null
    if (!ck) return null
    return encryptContent(content, ck, convId, purpose, convKeyIds.get(convId) ?? 1)
  }

  function releaseDecryptSlot(): () => void {
    let released = false
    return () => {
      if (released) return
      released = true
      activeDecrypts = Math.max(0, activeDecrypts - 1)
      while (activeDecrypts < MAX_ACTIVE_DECRYPTS) {
        const next = decryptQueueHigh.shift() ?? decryptQueueLow.shift()
        if (!next) break
        next()
      }
    }
  }

  // 排队时同时监听登出（runtimeAbort）与调用方取消信号；未排队不创建监听器。
  async function takeDecryptSlot(
    runtimeSignal: AbortSignal,
    signal?: AbortSignal,
    priority: DecryptPriority = 'realtime',
  ): Promise<(() => void) | null | 'busy'> {
    if (queueLength() >= MAX_DECRYPT_QUEUE) return 'busy'
    if (runtimeSignal.aborted || signal?.aborted) return null
    if (activeDecrypts < MAX_ACTIVE_DECRYPTS) {
      activeDecrypts += 1
      return releaseDecryptSlot()
    }
    const queue = priority === 'history' ? decryptQueueLow : decryptQueueHigh
    return await new Promise<(() => void) | null>((resolve) => {
      let settled = false
      const cleanup = () => {
        runtimeSignal.removeEventListener('abort', onAbort)
        signal?.removeEventListener('abort', onAbort)
      }
      const onAbort = () => {
        if (settled) return
        settled = true
        cleanup()
        const index = queue.indexOf(grant)
        if (index >= 0) queue.splice(index, 1)
        resolve(null)
      }
      const grant = () => {
        if (settled) return
        settled = true
        cleanup()
        activeDecrypts += 1
        resolve(releaseDecryptSlot())
      }
      runtimeSignal.addEventListener('abort', onAbort, { once: true })
      signal?.addEventListener('abort', onAbort, { once: true })
      queue.push(grant)
    })
  }

  function waitForDecryptRetry(ms: number, epoch: number, signal?: AbortSignal): Promise<void> {
    if (epoch !== runtimeEpoch || signal?.aborted) return Promise.resolve()
    return new Promise<void>((resolve) => {
      const finish = () => {
        clearTimeout(timer)
        signal?.removeEventListener('abort', finish)
        resolve()
      }
      const timer = setTimeout(finish, ms)
      signal?.addEventListener('abort', finish, { once: true })
    })
  }

  /** 准备解密候选密钥列表（当前版本、enc2 指定 keyId、历史版本与旧包装回退）。 */
  async function prepareDecryptKeys(
    convId: number,
    wanted: number | null,
    epoch: number,
  ): Promise<Uint8Array[]> {
    const ringHas = (id: number | null) => id === null || !!convKeyRing.get(convId)?.get(id)
    if (!convKeys.value[convId]) {
      try {
        await ensureKey(convId)
      } catch {
        // 取钥失败留给外层退避重试
      }
    }
    if (epoch === runtimeEpoch && !convKeys.value[convId]) return []
    if (wanted !== null && !ringHas(wanted)) {
      // 缺指定 keyId（可能刚被其他端轮换且广播尚未处理/漏帧）：强制刷新一次密钥列表
      try {
        const info = await fetchConvInfo(convId)
        if (epoch === runtimeEpoch) ingestKeyInfo(convId, info)
      } catch {
        // ignore
      }
    }
    const cached = candidateCache.get(convId)?.get(wanted)
    if (cached) return cached
    const list: Uint8Array[] = []
    const seen = new Set<Uint8Array>()
    const push = (bytes?: Uint8Array | null) => {
      if (bytes && !seen.has(bytes)) {
        seen.add(bytes)
        list.push(bytes)
      }
    }
    const ring = convKeyRing.get(convId)
    if (wanted !== null) push(ring?.get(wanted))
    push(keyBytesFor(convId))
    if (ring) {
      const ids = [...ring.keys()].sort((a, b) => b - a)
      for (const id of ids) push(ring.get(id))
    }
    push(convLegacyKeys.get(convId))
    let lists = candidateCache.get(convId)
    if (!lists) {
      lists = new Map()
      candidateCache.set(convId, lists)
    }
    lists.set(wanted, list)
    return list
  }

  /** 解密：失败返回 null（调用方显示「无法解密的加密消息」占位）。 */
  async function decrypt(
    convId: number,
    content: string,
    purpose: 'msg' | 'edit',
    options?: { signal?: AbortSignal; priority?: DecryptPriority },
  ): Promise<string | null> {
    if (!isEncrypted(content)) return null
    // 信封只解码一次：keyId 选择与后续候选密钥轮试复用同一份 nonce / 密文视图
    let parsed: ParsedEnvelope
    try {
      parsed = parseEnvelope(content)
    } catch {
      return null
    }
    const priority: DecryptPriority = options?.priority ?? 'realtime'
    // 取钥 / 账号解锁可能比消息到达晚几毫秒：短退避重试，
    // 避免首次失败就把「无法解密」闪到消息上。
    const epoch = runtimeEpoch
    const runtimeSignal = runtimeAbort.signal
    const external = options?.signal
    const stopped = () => epoch !== runtimeEpoch || !!external?.aborted
    for (let attempt = 0; attempt <= DECRYPT_RETRY_DELAYS.length; attempt += 1) {
      if (stopped()) return null
      // 取钥在槽位外完成：密钥未就绪时并发消息共用同一个取钥 flight，
      // 不会占满 16 个解密槽位把实时消息堵在队列里。
      let candidates: Uint8Array[] = []
      try {
        candidates = await prepareDecryptKeys(convId, parsed.keyId, epoch)
      } catch {
        candidates = []
      }
      if (stopped()) return null
      if (!candidates.length) {
        const retryDelay = DECRYPT_RETRY_DELAYS[attempt]
        if (retryDelay !== undefined) {
          await waitForDecryptRetry(retryDelay, epoch, external)
        }
        continue
      }
      const releaseResult = await takeDecryptSlot(runtimeSignal, external, priority)
      if (releaseResult === 'busy') {
        await waitForDecryptRetry(50, epoch, external)
        attempt -= 1
        continue
      }
      if (!releaseResult) return null
      const release = releaseResult
      if (stopped()) {
        // 槽位已拿到但调用已被取消/登出：必须先释放，否则 activeDecrypts 泄漏。
        release()
        return null
      }
      try {
        for (const ck of candidates) {
          try {
            const plain = await decryptParsed(parsed, ck, convId, purpose)
            return stopped() ? null : plain
          } catch {
            // 尝试下一个候选密钥
          }
        }
        // 所有候选密钥都解不开（损坏/密钥不匹配）属于确定性失败，直接落占位
        return null
      } finally {
        release()
      }
    }
    return null
  }

  /** 手动轮换会话密钥：服务端封存旧密钥并返回新 keyId，随后清空本地缓存重取密钥列表。 */
  async function rotateKey(convId: number): Promise<number> {
    const res = await e2eeApi.rotateConvKey(convId)
    forgetKey(convId)
    enabledCheckedAt.delete(convId)
    try {
      await refreshEnabled(convId)
    } catch {
      // 轮换已成功，刷新失败不影响后续重试
    }
    return res.keyId
  }

  /** 上报加密会话媒体引用，防 GC 误删。 */
  async function protectURLs(convId: number, urls: string[]): Promise<void> {
    if (!isEnabled(convId) || !urls.length) return
    try {
      await e2eeApi.addProtectedURLs(convId, urls)
    } catch {
      /* 不影响发送 */
    }
  }

  /** 登出清理全部内存密钥（本机加密 blob 保留，下次登录解锁）。 */
  function resetRuntime() {
    runtimeEpoch += 1
    runtimeAbort.abort()
    runtimeAbort = new AbortController()
    identity.value = null
    convKeys.value = {}
    convKeyBytes.clear()
    convKeyIds.clear()
    convKeyRing.clear()
    convLegacyKeys.clear()
    keyVersions.clear()
    candidateCache.clear()
    enabled.value = {}
    enabledCheckedAt.clear()
    keyFlights.clear()
    infoFlights.clear()
    clearCryptoKeyCache()
    // 清理旧版本可能残留在 localStorage 的明文 CK / 身份私钥
    clearLegacyLocalKeys()
  }

  /** 彻底清除本机当前账号身份与所有会话密钥（危险操作）。 */
  async function wipeLocal(): Promise<void> {
    await deleteLocalIdentity(identityId())
    identity.value = null
    resetRuntime()
  }

  return {
    identity,
    hasIdentity,
    hasLocalIdentity,
    isEnabled,
    setGlobalEnabled,
    createIdentity,
    restoreFromBackup,
    unlockLocal,
    refreshEnabled,
    applyRemoteState,
    ensureKey,
    enable,
    disable,
    rotateKey,
    redistribute,
    encrypt,
    decrypt,
    protectURLs,
    resetRuntime,
    wipeLocal,
  }
})
