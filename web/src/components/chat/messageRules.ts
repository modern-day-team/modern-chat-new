/**
 * 消息操作的前端规则判断（纯函数，便于回归测试）。
 *
 * 撤回时限原来在 MessagePane（右键菜单）与 MessageRow（行内「撤回」按钮）
 * 各写了一份完全相同的判断，任一处忘记跟随后台 recallMinutes 就会表现不一致；
 * 收敛到这里，两处共用同一口径。
 */
import type { Message } from '@/types/proto'

/**
 * 是否显示 / 允许「撤回」。
 * 仅自己的、已落库（id>0）、未撤回且在时限内的消息；recallMinutes=0 表示后台关闭撤回。
 * 只做前端提示，服务端仍会再校验一次。
 */
export function canRecallMessage(
  m: Message,
  currentUserId: number | undefined,
  recallMinutes: number,
  now = Date.now(),
): boolean {
  if (m.isRecalled || m.senderId !== currentUserId || m.id <= 0) return false
  if (recallMinutes <= 0) return false
  return now - new Date(m.createdAt).getTime() < recallMinutes * 60 * 1000
}