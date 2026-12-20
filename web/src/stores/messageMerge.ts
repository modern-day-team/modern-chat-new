import type { Message } from '@/types/proto'

/**
 * 服务端消息并入本地列表的核心算法（纯函数，不依赖 Vue / store 状态）。
 *
 * 原实现每次并入都要付出四遍全表成本：`new Set(list.map(id))`、`new Map(filter(clientMsgId))`、
 * `list.sort()`、`rebuildMsgIndex()`。会话缓存上限 800 条、群聊高峰期批量帧每秒十余次时，
 * 这四遍全表都在主线程上跑，直接表现为滚动掉帧。
 *
 * 这里保持同样的语义（按 id 去重、按 clientMsgId 确认本地乐观消息、已落库消息按 id 升序
 * 且 pending 固定在末尾），但把成本降到一遍线性归并：
 *   - 去重与 pending 匹配改由调用方已有的索引（O(1)），不再重建容器；
 *   - 列表本身保持有序，新增项只对「新增的那一小撮」排序再两路归并（O(n + k log k)），
 *     不再对整表 sort；
 *   - 返回「哪条是新增、哪条命中本地、哪条被裁掉」，让调用方增量维护索引，不用整体重建。
 *
 * 只有一种情况需要退回整表排序：命中的本地乐观消息拿到的服务端 id 小于当前最大 id
 * （多端乱序回执），此时新增项无法直接并入有序段。
 */

/** 一条 incoming 在合并后的落点。 */
export interface MergeResolution {
  /** 服务端下发的消息。 */
  incoming: Message
  /** 命中本地乐观消息时为其引用（调用方已通过 applyIncoming 合并字段）。 */
  existing?: Message
}

export interface MergeOutcome {
  /** 合并、排序、裁剪后的完整列表（新数组，调用方写回原数组以保持引用稳定）。 */
  list: Message[]
  /** 每条 incoming 的落点，顺序与入参一致。 */
  resolved: MergeResolution[]
  /** 因超出缓存上限被裁掉的旧消息（调用方需清索引）。 */
  dropped: Message[]
  /** 有序段是否被保持（false 表示命中乱序回执，已退回全表排序）。 */
  ordered: boolean
}

/** 调用方提供的索引查找与就地合并回调。 */
export interface MergeHooks {
  /** 按服务端 id 查本地已有消息（命中即重复，跳过）。 */
  byId: (id: number) => Message | undefined
  /** 按 clientMsgId 查本地乐观消息（命中即确认，不重复插入）。 */
  byClientId: (clientMsgId: string) => Message | undefined
  /**
   * 命中本地乐观消息时把服务端字段合进去（含 E2EE 明文保留、Agent 标记保留、
   * pending/failed 清理与索引换键）。**必须在排序前执行**：合并后 id 由负变正，
   * 排序依赖新的 id。
   */
  applyIncoming: (existing: Message, incoming: Message) => void
}

/** 服务端消息在前（按 id 升序），未落库的 pending（id<=0）固定在末尾。 */
export function isServerMessage(m: Message): boolean {
  return m.id > 0
}

/**
 * 两路归并：`base` 与 `add` 均已按 id 升序，且 add 中的元素不在 base 中。
 * 相等 id 时以 base 为准（重复项在调用前已过滤）。
 */
function mergeOrdered(base: readonly Message[], add: readonly Message[]): Message[] {
  if (add.length === 0) return base as Message[]
  if (base.length === 0) return add as Message[]
  const out: Message[] = []
  out.length = base.length + add.length
  let i = 0
  let j = 0
  let k = 0
  while (i < base.length && j < add.length) {
    const left = base[i] as Message
    const right = add[j] as Message
    if (left.id <= right.id) {
      out[k++] = left
      i++
    } else {
      out[k++] = right
      j++
    }
  }
  while (i < base.length) out[k++] = base[i++] as Message
  while (j < add.length) out[k++] = add[j++] as Message
  return out
}

/**
 * 已落库段长度与前缀是否有序。
 *
 * 正常情况下已落库段是列表前缀，扫到第一条 pending 即可停。这里顺带校验前缀是否
 * 按 id 递增：其他写入口（收到自己的回显、Agent 流式收尾）会直接往列表末尾 push，
 * 万一推入了更旧的 id，前缀就失序，必须退回整表排序而不是硬套归并。
 */
function scanServerPrefix(list: readonly Message[]): { len: number; sorted: boolean } {
  let len = 0
  while (len < list.length && isServerMessage(list[len] as Message)) len++
  for (let i = 1; i < len; i++) {
    if ((list[i - 1] as Message).id > (list[i] as Message).id) return { len, sorted: false }
  }
  return { len, sorted: true }
}

/**
 * 把服务端下发的一批消息并入本地列表。
 *
 * `list` 必须满足「已落库升序 + pending 在后」的不变式（调用方一直维持该不变式）。
 */
export function mergeServerMessages(
  list: readonly Message[],
  incoming: readonly Message[],
  hooks: MergeHooks,
  maxCached: number,
): MergeOutcome {
  // 边界与最大 id 必须在 applyIncoming 之前取：确认会把 pending 的 id 由负变正，
  // 之后再扫前缀就会把「刚变正的项」误算进已落库段。
  const { len: serverLen, sorted: prefixSorted } = scanServerPrefix(list)
  const lastServerID = serverLen > 0 ? (list[serverLen - 1] as Message).id : 0

  const resolved: MergeResolution[] = []
  const fresh: Message[] = []
  const confirmed: Message[] = []
  const seenIds = new Set<number>()

  for (const m of incoming) {
    // 同一批里重复下发同一个 id：只处理一次（旧实现会插入两条）
    if (seenIds.has(m.id)) continue
    // 已在本地：服务端分页与实时帧都会重复覆盖同一段，直接跳过
    if (hooks.byId(m.id)) {
      seenIds.add(m.id)
      continue
    }
    const existing = m.clientMsgId ? hooks.byClientId(m.clientMsgId) : undefined
    if (existing && !isServerMessage(existing)) {
      // 乐观消息确认：先合字段（id 由负变正），再按新 id 归位
      hooks.applyIncoming(existing, m)
      confirmed.push(existing)
      resolved.push({ incoming: m, existing })
    } else if (existing) {
      // 索引里已有同 clientMsgId 的已落库消息（本地索引缺项）：按重复处理
      resolved.push({ incoming: m, existing })
    } else {
      fresh.push(m)
      resolved.push({ incoming: m })
    }
    seenIds.add(m.id)
  }

  const addServer: Message[] = []
  const addPending: Message[] = []
  const pendingPart: Message[] = []
  // 前缀失序（其他写入口推入更旧 id）同样退回整表排序，行为与旧实现一致
  let outOfOrder = !prefixSorted

  for (const m of fresh) {
    if (isServerMessage(m)) addServer.push(m)
    else addPending.push(m)
  }
  for (const m of confirmed) {
    if (!isServerMessage(m)) continue
    // 乱序回执（多端同时发送时服务端 id 可能小于本地最大值）：有序段无法直接并入
    if (m.id < lastServerID) outOfOrder = true
    addServer.push(m)
  }
  // 尾部「夹在 pending 之后」的已落库消息：实时帧的直插路径（收到自己的回显 /
  // Agent 流式收尾）会直接 push 到列表末尾，此时列表并不满足「已落库段在前」。
  // 这些消息必须收进 addServer 一起归位，否则会被当成 pending 段过滤掉（消息凭空消失）。
  // 刚确认过的实例已经在 addServer 里，这里按引用跳过，避免同一气泡出现两次。
  const confirmedSet = new Set<Message>(confirmed)
  for (let i = serverLen; i < list.length; i++) {
    const m = list[i] as Message
    if (confirmedSet.has(m)) continue
    if (!isServerMessage(m)) {
      pendingPart.push(m)
      continue
    }
    if (m.id < lastServerID) outOfOrder = true
    addServer.push(m)
  }

  if (outOfOrder) {
    // 退回整表排序：与旧实现完全一致的行为，避免为了快而错序
    const merged = [...list, ...fresh]
    merged.sort((a, b) => {
      const aServer = a.id > 0
      const bServer = b.id > 0
      if (aServer && bServer) return a.id - b.id
      if (aServer !== bServer) return aServer ? -1 : 1
      return 0
    })
    return finish(merged, resolved, maxCached, false)
  }

  if (addServer.length > 1) addServer.sort((a, b) => a.id - b.id)

  const serverPart = serverLen > 0 ? list.slice(0, serverLen) : []
  const mergedServer = mergeOrdered(serverPart, addServer)

  return finish([...mergedServer, ...pendingPart, ...addPending], resolved, maxCached, true)
}

/** 裁剪超出上限的头部，并组装返回值。 */
function finish(
  list: Message[],
  resolved: MergeResolution[],
  maxCached: number,
  ordered: boolean,
): MergeOutcome {
  let dropped: Message[] = []
  if (list.length > maxCached) {
    dropped = list.slice(0, list.length - maxCached)
    list = list.slice(dropped.length)
  }
  return { list, resolved, dropped, ordered }
}
