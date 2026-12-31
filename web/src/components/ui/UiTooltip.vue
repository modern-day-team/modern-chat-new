<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'

/**
 * 文字提示（UnoCSS 实现，替代 TDesign Tooltip）。
 * hover / focus 时在元素上方居中显示；空间不足自动翻到下方并夹在视口内；
 * 纯展示，不接收鼠标事件。
 */
const props = withDefaults(defineProps<{ content?: string; disabled?: boolean }>(), { disabled: false })

const anchorEl = ref<HTMLElement | null>(null)
const tipEl = ref<HTMLElement | null>(null)
const show = ref(false)
const placed = ref(false)
const pos = ref({ left: 0, top: 0, below: false })

function place() {
  const r = anchorEl.value?.getBoundingClientRect()
  if (!r) return
  const tip = tipEl.value
  const tw = tip?.offsetWidth ?? 0
  const th = tip?.offsetHeight ?? 0
  const gap = 8
  const pad = 8
  const maxLeft = Math.max(pad, window.innerWidth - pad - tw)
  const left = Math.min(Math.max(r.left + r.width / 2 - tw / 2, pad), maxLeft)
  let top = r.top - gap
  let below = false
  // 顶部空间不足（例如认证页右上角快捷按钮）时翻到元素下方，避免被视口裁掉
  if (top - th < pad) {
    top = r.bottom + gap
    below = true
  }
  // 下方也放不下时退回上方并夹住顶部（极矮视口兜底）
  if (below && top + th > window.innerHeight - pad) {
    top = Math.max(pad, window.innerHeight - pad - th)
  }
  pos.value = { left, top, below }
  placed.value = true
}

async function open() {
  if (props.disabled || !props.content) return
  show.value = true
  await nextTick()
  place()
}

function close() {
  show.value = false
}

watch(show, (v) => {
  if (v) {
    window.addEventListener('resize', place)
    window.addEventListener('scroll', place, { capture: true, passive: true })
  } else {
    placed.value = false
    window.removeEventListener('resize', place)
    window.removeEventListener('scroll', place, true)
  }
})

onBeforeUnmount(() => {
  window.removeEventListener('resize', place)
  window.removeEventListener('scroll', place, true)
})
</script>

<template>
  <span
    ref="anchorEl"
    class="inline-flex items-center"
    @mouseenter="open"
    @mouseleave="close"
    @focusin="open"
    @focusout="close"
  >
    <slot />
  </span>

  <Teleport to="body">
    <Transition name="ui-tip">
      <div
        v-if="show && content && !disabled"
        ref="tipEl"
        class="ui-tooltip"
        :class="{ 'is-below': pos.below }"
        role="tooltip"
        :style="{
          left: `${pos.left}px`,
          top: `${pos.top}px`,
          visibility: placed ? 'visible' : 'hidden',
        }"
      >
        {{ content }}
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.ui-tooltip {
  position: fixed;
  z-index: 3000;
  width: max-content;
  max-width: min(260px, calc(100vw - 16px));
  padding: 4px 8px;
  border-radius: var(--mc-radius-sm);
  background: var(--mc-overlay-strong);
  color: var(--td-text-color-anti);
  font-size: 12px;
  line-height: 1.4;
  text-align: center;
  white-space: normal;
  overflow-wrap: anywhere;
  pointer-events: none;
  box-shadow: var(--mc-elev-2);
  /* pos.left 已是提示框左边缘，只需把上方模式整体上移自身高度 */
  transform: translateY(-100%);
}

.ui-tooltip.is-below {
  transform: none;
}

.ui-tip-enter-active,
.ui-tip-leave-active {
  transition: opacity var(--mc-dur-instant) var(--mc-ease-in-out);
}

.ui-tip-enter-from,
.ui-tip-leave-to {
  opacity: 0;
}
</style>
