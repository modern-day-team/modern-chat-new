<script setup lang="ts">
import { computed, ref } from 'vue'
import { CloseIcon } from '@/components/ui/icons'

/**
 * 基础输入框（UnoCSS 实现，替代 TDesign Input）。
 *
 * 兼容 TDesign 的常用能力，方便逐文件替换：
 * - `#prefix-icon` 插槽（前置图标）
 * - `size`: small / medium / large
 * - 通过 ref 调用 `focus()`（AddFriendDialog 打开时需要自动聚焦）
 */
const props = withDefaults(
  defineProps<{
    modelValue?: string
    placeholder?: string
    clearable?: boolean
    disabled?: boolean
    size?: 'small' | 'medium' | 'large'
    type?: 'text' | 'password' | 'email'
    maxlength?: number
    /** 透传给内部 input：外层 <label for> 与读屏软件都靠它关联 */
    id?: string
    ariaLabel?: string
    /** 校验失败：红边框（配合持久内联错误文案使用） */
    invalid?: boolean
  }>(),
  { modelValue: '', clearable: false, disabled: false, size: 'medium', type: 'text', invalid: false },
)

const emit = defineEmits<{
  'update:modelValue': [value: string]
  enter: []
  change: [value: string]
  clear: []
  /** 失焦：供表单做单字段校验（空值不会触发 change，只能靠 blur） */
  blur: []
}>()

const inputEl = ref<HTMLInputElement | null>(null)
defineExpose({ focus: () => inputEl.value?.focus() })

const wrapCls = computed(() => [
  // min-w-0：在 flex 行里（如会话栏搜索框 + 按钮）100% 宽度会因输入框的内秉宽度
  // 撑出容器（手机 16px 字号下最明显），必须允许收缩到可用宽度
  'flex items-center gap-1.5 w-full min-w-0 rounded-md border bg-surface transition-colors',
  props.size === 'small' ? 'h-7 px-2' : props.size === 'large' ? 'h-10 px-3' : 'h-8 px-2.5',
  props.disabled
    ? 'border-line opacity-60 cursor-not-allowed'
      : props.invalid
      ? 'border-danger-line-strong'
      : 'border-line hover:border-brand-line-strong focus-within:border-brand',
])

const inputCls = computed(() => [
  'flex-1 min-w-0 bg-transparent outline-none border-none',
  props.size === 'small' ? 'text-[12px]' : props.size === 'large' ? 'text-[16px]' : 'text-[13px]',
  'text-ink placeholder:text-ink-3',
])

function onInput(e: Event) {
  emit('update:modelValue', (e.target as HTMLInputElement).value)
}

/**
 * 回车触发 enter 事件。
 * 中文输入法选词时按回车只是上屏，不应触发提交（搜索 / 公告都会误发）。
 */
function onKeydown(e: KeyboardEvent) {
  if (e.key !== 'Enter' || e.isComposing || e.keyCode === 229) return
  e.preventDefault()
  emit('enter')
}

function onChange(e: Event) {
  emit('change', (e.target as HTMLInputElement).value)
}

function clear() {
  emit('update:modelValue', '')
  emit('change', '')
  emit('clear')
  inputEl.value?.focus()
}
</script>

<template>
  <div :class="wrapCls">
    <span v-if="$slots['prefix-icon']" class="flex-shrink-0 flex items-center text-ink-3">
      <slot name="prefix-icon" />
    </span>
    <input
      ref="inputEl"
      :id="id"
      :value="modelValue"
      :type="type"
      :aria-label="ariaLabel"
      :placeholder="placeholder"
      :disabled="disabled"
      :maxlength="maxlength"
      :class="inputCls"
      @input="onInput"
      @change="onChange"
      @keydown.enter="onKeydown"
      @blur="emit('blur')"
    />
    <button
      v-if="clearable && modelValue && !disabled"
      type="button"
      class="flex-shrink-0 w-4 h-4 flex items-center justify-center rounded-full border-none bg-transparent text-ink-3 hover:text-ink hover:bg-hover"
      aria-label="clear"
      @click="clear"
    >
      <CloseIcon class="text-[13px]" />
    </button>
  </div>
</template>
