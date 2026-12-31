<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'

import { useAppI18n } from '@/composables/useAppI18n'
import {
  handleTabKey,
  isTopModal,
  isTopOverlay,
  lockBodyScroll,
  registerOverlay,
  unlockBodyScroll,
  unregisterOverlay,
} from '@/composables/useOverlay'

/**
 * 右侧抽屉（UnoCSS 实现，替代 TDesign Drawer）。
 * 关闭途径：右上角 ×、点遮罩、Esc。
 */
const props = withDefaults(
  defineProps<{
    visible?: boolean
    header?: string
    /** 宽度，数字按 px 处理 */
    size?: string | number
  }>(),
  { size: 420 },
)

const emit = defineEmits<{ 'update:visible': [value: boolean] }>()
const { t } = useAppI18n()

const widthStyle = computed(() => (typeof props.size === 'number' ? `${props.size}px` : props.size))

function close() {
  emit('update:visible', false)
}

const panelEl = ref<HTMLElement | null>(null)
let restoreFocus: HTMLElement | null = null
let scrollLocked = false
let overlayId: symbol | null = null

watch(
  () => props.visible,
  async (v) => {
    if (v) {
      if (!overlayId) overlayId = registerOverlay(true)
      restoreFocus = document.activeElement as HTMLElement | null
      if (!scrollLocked) {
        lockBodyScroll()
        scrollLocked = true
      }
      await nextTick()
      panelEl.value?.focus()
    } else {
      unregisterOverlay(overlayId)
      overlayId = null
      if (scrollLocked) {
        unlockBodyScroll()
        scrollLocked = false
      }
      restoreFocus?.focus?.()
      restoreFocus = null
    }
  },
  { immediate: true },
)

function onKeydown(e: KeyboardEvent) {
  if (!props.visible || !isTopOverlay(overlayId)) return
  if (e.key === 'Escape') {
    // 只关最上层浮层：抽屉里弹确认框时 Esc 不应把抽屉一起关掉
    e.stopImmediatePropagation()
    close()
    return
  }
  // Tab 环在抽屉内：否则焦点会走到背后页面的列表上，误触切换会话
  if (isTopModal(overlayId)) handleTabKey(e, panelEl.value)
}

onMounted(() => document.addEventListener('keydown', onKeydown))
onBeforeUnmount(() => {
  document.removeEventListener('keydown', onKeydown)
  unregisterOverlay(overlayId)
  overlayId = null
  if (scrollLocked) {
    unlockBodyScroll()
    scrollLocked = false
  }
})
</script>

<template>
  <Teleport to="body">
    <Transition name="ui-dw">
      <div v-if="visible" class="ui-drawer__mask" @click.self="close">
        <aside
          ref="panelEl"
          class="ui-drawer"
          role="dialog"
          aria-modal="true"
          tabindex="-1"
          :style="{ width: widthStyle }"
        >
          <header class="ui-drawer__head">
            <span class="ui-drawer__title">{{ header }}</span>
            <button
              type="button"
              class="ui-drawer__close"
              :aria-label="t('common.close')"
              @click="close"
            >
              ×
            </button>
          </header>
          <div class="ui-drawer__body">
            <slot />
          </div>
        </aside>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.ui-drawer__mask {
  position: fixed;
  inset: 0;
  z-index: 2500;
  display: flex;
  justify-content: flex-end;
  background: var(--mc-overlay);
}

.ui-drawer {
  display: flex;
  flex-direction: column;
  height: 100%;
  /* 抽屉是 fixed 浮层，不跟 body 的安全区内边距走：
     顶部补刘海、底部补手势条，头部与底部内容才不会被系统 UI 盖住 */
  height: 100dvh;
  padding-top: var(--mc-safe-top);
  padding-bottom: var(--mc-safe-bottom);
  max-width: 100vw;
  background: var(--mc-material);
  backdrop-filter: var(--mc-blur);
  box-shadow: var(--mc-elev-3);
}

.ui-drawer__head {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 16px 16px;
  border-bottom: 1px solid var(--mc-hairline);
}

.ui-drawer__title {
  flex: 1;
  min-width: 0;
  font-size: var(--mc-fs-title);
  font-weight: 600;
  color: var(--td-text-color-primary);
}

.ui-drawer__close {
  flex-shrink: 0;
  width: 24px;
  height: 24px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: none;
  border-radius: var(--mc-radius-sm);
  background: transparent;
  color: var(--td-text-color-placeholder);
  font-size: 18px;
  line-height: 1;
  cursor: pointer;
}

.ui-drawer__close:hover {
  background: var(--td-bg-color-container-hover);
  color: var(--td-text-color-primary);
}

.ui-drawer__body {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: 16px 16px;
}

.ui-dw-enter-active,
.ui-dw-leave-active {
  transition: opacity var(--mc-dur-base) var(--mc-ease-in-out);
}

.ui-dw-enter-active .ui-drawer,
.ui-dw-leave-active .ui-drawer {
  transition: transform var(--mc-dur-base) var(--mc-ease-out);
}

.ui-dw-enter-from,
.ui-dw-leave-to {
  opacity: 0;
}

.ui-dw-enter-from .ui-drawer,
.ui-dw-leave-to .ui-drawer {
  transform: translateX(16px);
}

@media (max-width: 767px) {
  /* 手机上抽屉基本占满宽度（面板自带 max-width:100vw），内边距收一档 */
  .ui-drawer__head {
    padding: 14px 14px;
  }

  .ui-drawer__body {
    padding: 14px;
  }
}

@media (prefers-reduced-motion: reduce) {
  .ui-dw-enter-active,
  .ui-dw-leave-active,
  .ui-dw-enter-active .ui-drawer,
  .ui-dw-leave-active .ui-drawer {
    transition: none;
  }
}
</style>
