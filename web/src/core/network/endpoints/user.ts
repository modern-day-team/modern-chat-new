import { http } from '../http'
import { seg } from './paths'
import type { FriendItem, FriendOutgoingItem, FriendRequestItem, User } from '@/types/proto'

export const userApi = {
  search: (kw: string) => http.get<User[]>('/users/search', { kw }),
  /** 查询我是否拉黑了该用户 */
  blockStatus: (userId: number) => http.get<{ blocked: boolean }>(`/users/${userId}/block`),
  block: (userId: number) => http.post<{ ok: true }>(`/users/${userId}/block`),
  unblock: (userId: number) => http.delete<{ ok: true }>('/users' + seg(userId) + '/block'),
}

// ===== 好友 =====

export const friendApi = {
  list: () => http.get<FriendItem[]>('/friends'),
  requests: () => http.get<FriendRequestItem[]>('/friends/requests'),
  outgoing: () => http.get<FriendOutgoingItem[]>('/friends/outgoing'),
  apply: (toUsername: string) => http.post<{ ok: true }>('/friends/apply', { toUsername }),
  handle: (requestId: number, accept: boolean) => http.post<{ ok: true }>('/friends/handle', { requestId, accept }),
  withdraw: (requestId: number) => http.post<{ ok: true }>('/friends/withdraw', { requestId }),
  remove: (friendId: number) => http.delete<{ ok: true }>('/friends' + seg(friendId)),
}

// ===== 会话 / 消息 =====
