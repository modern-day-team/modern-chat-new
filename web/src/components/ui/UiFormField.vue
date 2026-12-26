<script setup lang="ts">
/**
 * 表单字段壳（UnoCSS 实现，替代 TDesign FormItem / Naive NFormItem）。
 *
 * 只负责「控件 + 错误文案」的排版，不内置校验库：
 * 站内需要校验的只有登录/注册与找回密码两处，规则都是单字段的必填、长度与一致性，
 * 调用方用一个 `error` 字符串持有结果即可，比引入校验引擎更直观。
 *
 * 错误文案挂在控件下方，出现时会把后续字段下推——这是刻意的：
 * 错误可见性优先于「布局不跳动」，否则密集表单里的红字会被忽略。
 */
const props = defineProps<{
  /** 错误文案；有值时同时通过作用域插槽把 invalid 透给控件（红边框） */
  error?: string
}>()
</script>

<template>
  <div class="flex flex-col gap-1 min-w-0">
    <slot :invalid="!!props.error" />
    <p v-if="props.error" class="text-[12px] leading-[1.4] text-danger" role="alert">
      {{ props.error }}
    </p>
  </div>
</template>