import { DialogPlugin } from '@/components/ui/feedback'

/**
 * 二次确认弹框：resolve true = 用户点了确认，false = 取消 / 关闭。
 *
 * 调整角色、强制卸载 / 下架插件这类破坏性操作共用同一套关闭行为（hide 而不是
 * destroy，避免关闭动画被跳过），保证各面板的弹框手感一致。
 */
export function confirmDialog(header: string, body: string): Promise<boolean> {
  return new Promise((resolve) => {
    const d = DialogPlugin.confirm({
      header,
      body,
      onConfirm: () => {
        d.hide()
        resolve(true)
      },
      onClose: () => {
        d.hide()
        resolve(false)
      },
    })
  })
}
