import { ref } from 'vue'
import { defineStore } from 'pinia'

/**
 * 全站未读总数（浏览器标签页标题角标用）。
 *
 * 独立成超轻 store：App.vue 只依赖这一个求和结果，不再为了它静态 import
 * 整个会话状态机（conversations store 含 WS 帧处理、E2EE、分页与索引，
 * 压缩后约 17KB）。会话 store 加载后会把总数同步进来。
 */
export const useBadgeStore = defineStore('badge', () => {
  const unreadTotal = ref(0)

  function setUnreadTotal(n: number) {
    if (n >= 0 && n !== unreadTotal.value) unreadTotal.value = n
  }

  return { unreadTotal, setUnreadTotal }
})