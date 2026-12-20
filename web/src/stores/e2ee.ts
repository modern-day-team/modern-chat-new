// E2EE 会话级端到端加密的状态管理：身份密钥、会话密钥环、收发加解密。
// 服务端只搬公钥、密文备份与会话密钥封装；本机私钥以口令加密 blob 存 IndexedDB，
// 明文私钥只在解锁后的内存中存在，不再明文写入 localStorage。
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'

import { bytesToBase64Url, base64UrlToBytes } from '@/core/crypto/encoding'
import {
  clearCryptoKeyCache,
  decryptContent,
  encryptContent,
  isEncrypted,
} from '@/core/crypto/message'
import { e2eeApi, convApi } from '@/core/network/endpoints'

const IK_KEY = 'mc_e2ee_ik'
const IDB_NAME = 'modernchat-e2ee'
const IDB_STORE = 'identity'

type IdentityCrypto = typeof import('@/core/crypto/identity')
type ConversationCrypto = typeof import('@/core/crypto/conversation')
type ConvKeyInfo = Awaited<ReturnType<typeof e2eeApi.getConvKey>>

let identityCryptoPromise: Promise<IdentityCrypto> | null = null
let conversationCryptoPromise: Promise<ConversationCrypto> | null = null

function loadIdentityCrypto(): Promise<IdentityCrypto> {
  return (identityCryptoPromise ??= import('@/core/crypto/identity'))
}

function loadConversationCrypto(): Promise<ConversationCrypto> {
  return (conversationCryptoPromise ??= import('@/core/crypto/conversation'))
}

interface LocalIdentityRecord {
  id: 'self'
  blob: string
  publicKey: string
  updatedAt: number
}

function readLocal(key: string): string | null {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}
function writeLocal(key: string, value: string) {
  try {
    localStorage.setItem(key, value)
  } catch {
    /* 隐私模式忽略 */
  }
}
function removeLocal(key: string) {
  try {
    localStorage.removeItem(key)
  } catch {
    /* 忽略 */
  }
}
function ckKey(convId: number): string {
  return `mc_e2ee_ck_${convId}`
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

async function loadLocalIdentity(): Promise<LocalIdentityRecord | null> {
  const db = await openIdentityDB()
  if (!db) return null
  return new Promise((resolve, reject) => {
    const tx = db.transaction(IDB_STORE, 'readonly')
    const req = tx.objectStore(IDB_STORE).get('self')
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

async function saveLocalIdentity(blob: string, publicKey: string): Promise<void> {
  const db = await openIdentityDB()
  if (!db) return
  const row: LocalIdentityRecord = { id: 'self', blob, publicKey, updatedAt: Date.now() }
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

async function deleteLocalIdentity(): Promise<void> {
  const db = await openIdentityDB()
  if (!db) return
  await new Promise<void>((resolve, reject) => {
    const tx = db.transaction(IDB_STORE, 'readwrite')
    tx.objectStore(IDB_STORE).delete('self')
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
  // 明文私钥（base64url 32 字节）只在本 store 内存中；刷新页面需重新解锁。
  const identity = ref<string | null>(null)
  // 会话密钥缓存：convId -> base64url(CK)
  const convKeys = ref<Record<number, string>>({})
  // 同一会话的取钥请求合并：打开含 30–100 条密文历史的会话时，
  // mergeServerPage 会逐条触发 decrypt，旧实现会并发发出同样数量的
  // getConvKey 请求。in-flight 只保留到 Promise 落定，失败也允许下一条重试。
  const keyFlights = new Map<number, Promise<boolean>>()
  // 同一会话的会话信息（开关 + 密钥）请求合并：openConversation 的 refreshEnabled
  // 与随后解密触发的 ensureKey 共用一次 GET，不再重复拉取。
  const infoFlights = new Map<number, Promise<ConvKeyInfo>>()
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
  const decryptQueue: Array<() => void> = []
  // 会话 E2EE 开关（从服务端 getConvKey / e2ee_state 帧同步）
  const enabled = ref<Record<number, boolean>>({})

  const hasIdentity = computed(() => !!identity.value)

  /** 本机是否已有加密身份 blob（含待迁移的旧版明文副本）。 */
  async function hasLocalIdentity(): Promise<boolean> {
    if (readLocal(IK_KEY)) return true
    return (await loadLocalIdentity()) !== null
  }

  /** 创建身份（首次使用）：本地生成 X25519，上传公钥与口令加密的备份。 */
  async function createIdentity(passphrase: string): Promise<void> {
    const { generateIdentityKey, backupIdentity } = await loadIdentityCrypto()
    const pair = generateIdentityKey()
    const backup = await backupIdentity(pair.privateKey, passphrase)
    await e2eeApi.putIdentity(pair.publicKey, backup)
    await saveLocalIdentity(backup, pair.publicKey)
    removeLocal(IK_KEY)
    identity.value = bytesToBase64Url(pair.privateKey)
  }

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
    await saveLocalIdentity(info.backup, pub)
    removeLocal(IK_KEY)
    identity.value = bytesToBase64Url(priv)
    return true
  }

  /**
   * 解锁本机加密身份：优先读 IndexedDB 加密 blob；若发现旧版明文 localStorage
   * 副本则用它重新生成加密 blob 并清理明文。解锁后公钥必须匹配记录值。
   */
  async function unlockLocal(passphrase: string): Promise<boolean> {
    const { restoreIdentity, publicKeyOf, backupIdentity } = await loadIdentityCrypto()
    const record = await loadLocalIdentity()
    if (record) {
      const priv = await restoreIdentity(record.blob, passphrase)
      if (publicKeyOf(priv) !== record.publicKey) {
        throw new Error('本机加密身份校验失败')
      }
      identity.value = bytesToBase64Url(priv)
      return true
    }
    const legacy = readLocal(IK_KEY)
    if (!legacy) return false
    const priv = base64UrlToBytes(legacy)
    const pub = publicKeyOf(priv)
    await saveLocalIdentity(await backupIdentity(priv, passphrase), pub)
    removeLocal(IK_KEY)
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
    const epoch = runtimeEpoch
    try {
      const info = await fetchConvInfo(convId)
      if (epoch !== runtimeEpoch) return false
      enabled.value[convId] = info.enabled
      // 托管密钥顺手写入缓存：随后解密/发送无需再请求一次 getConvKey。
      if (info.key) {
        convKeys.value[convId] = info.key
        writeLocal(ckKey(convId), info.key)
      }
      return info.enabled
    } catch {
      return false
    }
  }

  /** 服务端广播 e2ee_state 后就地同步开关，不重新拉接口。 */
  function applyRemoteState(convId: number, stateEnabled: boolean): void {
    enabled.value[convId] = stateEnabled
    if (!stateEnabled) delete convKeys.value[convId]
  }

  const isEnabled = (convId: number) => !!enabled.value[convId]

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
      convKeys.value[convId] = info.key
      writeLocal(ckKey(convId), info.key)
      return true
    }

    // 兼容旧路径：成员之间用身份公钥封装的会话密钥
    if (info.found && info.fromPublicKey && info.wrappedKey && identity.value) {
      try {
        const myPriv = base64UrlToBytes(identity.value)
        const { unwrapConversationKey } = await loadConversationCrypto()
        const ck = await unwrapConversationKey(info.wrappedKey, myPriv, info.fromPublicKey, convId)
        if (epoch !== runtimeEpoch) return false
        convKeys.value[convId] = bytesToBase64Url(ck)
        writeLocal(ckKey(convId), convKeys.value[convId])
        return true
      } catch {
        // 密钥封装损坏 / 身份不匹配：不要抛出未处理 rejection，调用方按
        // 「暂时无法解密」占位；下次打开会话仍可重试。
        return false
      }
    }

    // 已有本地 CK（换设备尚未分发的兜底）：直接采用
    const local = readLocal(ckKey(convId))
    if (local) {
      convKeys.value[convId] = local
      return true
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
    convKeys.value[convId] = bytesToBase64Url(ck)
    writeLocal(ckKey(convId), convKeys.value[convId])
    enabled.value[convId] = true
    return true
  }

  /** 关闭会话 E2EE（只切开关，不删密钥，历史密文仍可解；服务端限群主/管理员）。 */
  async function disable(convId: number): Promise<void> {
    await e2eeApi.setEnabled(convId, false)
    enabled.value[convId] = false
  }

  /** 为后来加入/新注册 E2EE 的成员补发会话密钥。 */
  async function redistribute(convId: number): Promise<boolean> {
    const cached = convKeys.value[convId] ?? readLocal(ckKey(convId))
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
    if (!ok || !convKeys.value[convId]) return null
    return encryptContent(content, base64UrlToBytes(convKeys.value[convId]), convId, purpose)
  }

  /** 解密：失败返回 null（调用方显示「无法解密的加密消息」占位）。 */
  function linkDecryptSignal(signal?: AbortSignal): { signal: AbortSignal; dispose: () => void } {
    const controller = new AbortController()
    const runtimeSignal = runtimeAbort.signal
    const abort = () => controller.abort()
    if (runtimeSignal.aborted || signal?.aborted) {
      controller.abort()
      return { signal: controller.signal, dispose: () => {} }
    }
    runtimeSignal.addEventListener('abort', abort, { once: true })
    signal?.addEventListener('abort', abort, { once: true })
    return {
      signal: controller.signal,
      dispose: () => {
        runtimeSignal.removeEventListener('abort', abort)
        signal?.removeEventListener('abort', abort)
      },
    }
  }

  function releaseDecryptSlot(): () => void {
    let released = false
    return () => {
      if (released) return
      released = true
      activeDecrypts = Math.max(0, activeDecrypts - 1)
      while (activeDecrypts < MAX_ACTIVE_DECRYPTS && decryptQueue.length > 0) {
        decryptQueue.shift()!()
      }
    }
  }

  async function takeDecryptSlot(signal: AbortSignal): Promise<(() => void) | null | 'busy'> {
    if (decryptQueue.length >= MAX_DECRYPT_QUEUE) return 'busy'
    if (signal.aborted) return null
    if (activeDecrypts < MAX_ACTIVE_DECRYPTS) {
      activeDecrypts += 1
      return releaseDecryptSlot()
    }
    return await new Promise<(() => void) | null>((resolve) => {
      const onAbort = () => {
        const index = decryptQueue.indexOf(grant)
        if (index >= 0) decryptQueue.splice(index, 1)
        resolve(null)
      }
      const grant = () => {
        signal.removeEventListener('abort', onAbort)
        if (signal.aborted) {
          resolve(null)
          return
        }
        activeDecrypts += 1
        resolve(releaseDecryptSlot())
      }
      signal.addEventListener('abort', onAbort, { once: true })
      decryptQueue.push(grant)
    })
  }

  function waitForDecryptRetry(ms: number, epoch: number, signal: AbortSignal): Promise<void> {
    if (epoch !== runtimeEpoch || signal.aborted) return Promise.resolve()
    return new Promise<void>((resolve) => {
      const finish = () => {
        clearTimeout(timer)
        signal.removeEventListener('abort', finish)
        resolve()
      }
      const timer = setTimeout(finish, ms)
      signal.addEventListener('abort', finish, { once: true })
    })
  }

  function withDecryptAbort<T>(
    promise: Promise<T>,
    signal: AbortSignal,
  ): Promise<{ aborted: true; settled: Promise<T> } | { aborted: false; value: T }> {
    if (signal.aborted) return Promise.resolve({ aborted: true, settled: promise })
    return new Promise((resolve, reject) => {
      const onAbort = () => {
        signal.removeEventListener('abort', onAbort)
        resolve({ aborted: true, settled: promise })
      }
      signal.addEventListener('abort', onAbort, { once: true })
      promise.then(
        (value) => {
          signal.removeEventListener('abort', onAbort)
          resolve({ aborted: false, value })
        },
        (error) => {
          signal.removeEventListener('abort', onAbort)
          reject(error)
        },
      )
    })
  }

  async function decrypt(
    convId: number,
    content: string,
    purpose: 'msg' | 'edit',
    options?: { signal?: AbortSignal },
  ): Promise<string | null> {
    if (!isEncrypted(content)) return null
    // 取钥 / 账号解锁可能比消息到达晚几毫秒：短退避重试，
    // 避免首次失败就把「无法解密」闪到消息上。
    const epoch = runtimeEpoch
    const linked = linkDecryptSignal(options?.signal)
    const signal = linked.signal
    try {
      for (let attempt = 0; attempt <= DECRYPT_RETRY_DELAYS.length; attempt += 1) {
        if (epoch !== runtimeEpoch || signal.aborted) return null
        const releaseResult = await takeDecryptSlot(signal)
        if (releaseResult === 'busy') {
          await waitForDecryptRetry(50, epoch, signal)
          attempt -= 1
          continue
        }
        if (!releaseResult) return null
        const release = releaseResult
        let releaseDeferred = false
        try {
          if (epoch !== runtimeEpoch || signal.aborted) return null
          const keyResult = await withDecryptAbort(ensureKey(convId), signal)
          if (keyResult.aborted) {
            releaseDeferred = true
            void keyResult.settled.then(
              () => release(),
              () => release(),
            )
            return null
          }
          const ok = keyResult.value
          if (epoch !== runtimeEpoch || signal.aborted) return null
          if (ok && convKeys.value[convId]) {
            const plainResult = await withDecryptAbort(
              decryptContent(content, base64UrlToBytes(convKeys.value[convId]), convId, purpose),
              signal,
            )
            if (plainResult.aborted) {
              releaseDeferred = true
              void plainResult.settled.then(
                () => release(),
                () => release(),
              )
              return null
            }
            const plain = plainResult.value
            return epoch === runtimeEpoch && !signal.aborted ? plain : null
          }
        } catch {
          // 取钥或存储暂时失败：等待后重试同一把密钥。
        } finally {
          if (!releaseDeferred) release()
        }
        const retryDelay = DECRYPT_RETRY_DELAYS[attempt]
        if (retryDelay !== undefined) {
          await waitForDecryptRetry(retryDelay, epoch, signal)
        }
      }
      return null
    } finally {
      linked.dispose()
    }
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
    enabled.value = {}
    keyFlights.clear()
    infoFlights.clear()
    clearCryptoKeyCache()
  }

  /** 彻底清除本机身份与所有会话密钥（危险操作）。 */
  async function wipeLocal(): Promise<void> {
    await deleteLocalIdentity()
    removeLocal(IK_KEY)
    identity.value = null
    for (const k of Object.keys(convKeys.value)) removeLocal(ckKey(Number(k)))
    resetRuntime()
  }

  return {
    identity,
    hasIdentity,
    hasLocalIdentity,
    isEnabled,
    createIdentity,
    restoreFromBackup,
    unlockLocal,
    refreshEnabled,
    applyRemoteState,
    ensureKey,
    enable,
    disable,
    redistribute,
    encrypt,
    decrypt,
    protectURLs,
    resetRuntime,
    wipeLocal,
  }
})
