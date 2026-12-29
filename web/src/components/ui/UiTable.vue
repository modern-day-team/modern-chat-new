<script setup lang="ts" generic="T extends object">
import { computed, getCurrentInstance, useSlots } from 'vue'

import { useAppI18n } from '@/composables/useAppI18n'
import UiPagination from './UiPagination.vue'

/**
 * 后台表格（原生 table + UnoCSS 实现，替代 NaiveTable / NDataTable）。
 *
 * 契约与旧封装保持一致，调用点只需换标签：
 * - 列用 `colKey / title / width` 描述，单元格一律走具名插槽 `#<colKey>="{ row }"`，
 *   没有插槽时按字段名取值；
 * - 分页沿用 `{ current, pageSize, total }` + `page-change` 语义；
 * - `row-key`、`row-click`、`loading`、`#empty` 同名同义。
 *
 * table-layout: fixed 是刻意的：列宽由列描述里的 width 决定，
 * 没有 width 的列平分剩余宽度，省略号（ellipsis）也才裁得动。
 */
interface McTableColumn {
  colKey?: string
  key?: string
  title: string
  width?: number
  align?: 'left' | 'center' | 'right'
  ellipsis?: boolean
}

interface McTablePagination {
  current: number
  pageSize: number
  total: number
}

const props = withDefaults(
  defineProps<{
    data: T[]
    columns: McTableColumn[]
    rowKey?: string
    loading?: boolean
    pagination?: McTablePagination
    pageSizes?: number[]
  }>(),
  { rowKey: 'id', loading: false, pageSizes: () => [10, 20, 50, 100] },
)

const emit = defineEmits<{
  (e: 'page-change', info: { current: number; pageSize: number }): void
  (e: 'row-click', ctx: { row: T; event: MouseEvent | KeyboardEvent; index: number }): void
}>()

// 单元格插槽按 colKey 动态命名，用索引签名统一声明 props，
// 泛型 T 让调用方模板里的 { row } 拿到自己的行类型而不是 object；
// empty 是空态占位，不消费行数据，单独声明为无参数插槽
defineSlots<
  {
    empty?: () => unknown
  } & Record<string, (props: { row: T }) => unknown>
>()

const { t } = useAppI18n()
const slots = useSlots()

// 只有调用方真的监听 row-click 时才给手型光标，否则用户表会凭空多一个「看起来能点」的错觉
const instance = getCurrentInstance()
const clickable = () => typeof instance?.vnode.props?.onRowClick === 'function'

const normColumns = computed(() =>
  props.columns.map((c) => ({ ...c, key: c.colKey ?? c.key ?? '' })),
)

/** 加载中不渲染数据行：避免旧数据在刷新时闪一下再被替换 */
const rows = computed(() => (props.loading ? [] : props.data))

const colCount = computed(() => normColumns.value.length)

let missingKeyWarned = false

function keyOf(row: T, index: number) {
  const value = (row as Record<string, unknown>)[props.rowKey]
  if (typeof value === 'string' || typeof value === 'number') return value
  if (!missingKeyWarned) {
    missingKeyWarned = true
    console.warn(`[UiTable] 行数据缺少唯一键 "${props.rowKey}"，已回退为行索引作为 rowKey`)
  }
  return `__mc_row_${index}`
}

function cellText(row: T, key: string) {
  const value = (row as Record<string, unknown>)[key]
  return value === null || value === undefined ? '' : String(value)
}

function isInteractiveTarget(target: EventTarget | null): boolean {
  if (!(target instanceof Element)) return false
  return target.closest('a, button, input, select, textarea, [role="button"]') !== null
}

function onRowClick(row: T, event: MouseEvent, index: number) {
  if (!clickable()) return
  if (isInteractiveTarget(event.target)) return
  emit('row-click', { row, event, index })
}

function onRowKeydown(row: T, event: KeyboardEvent, index: number) {
  if (!clickable()) return
  if (event.key !== 'Enter' && event.key !== ' ') return
  if (isInteractiveTarget(event.target)) return
  event.preventDefault()
  emit('row-click', { row, event, index })
}

function onPageChange(current: number) {
  if (!props.pagination) return
  emit('page-change', { current, pageSize: props.pagination.pageSize })
}

function onPageSizeChange(pageSize: number) {
  emit('page-change', { current: 1, pageSize })
}
</script>

<template>
  <div class="mc-uitable">
    <div class="mc-uitable__scroll">
      <table class="mc-uitable__table">
        <colgroup>
          <col
            v-for="c in normColumns"
            :key="c.key"
            :style="c.width ? { width: `${c.width}px` } : undefined"
          />
        </colgroup>
        <thead>
          <tr>
            <th
              v-for="c in normColumns"
              :key="c.key"
              class="mc-uitable__head"
              :style="c.align ? { textAlign: c.align } : undefined"
            >
              {{ c.title }}
            </th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="loading">
            <td :colspan="colCount" class="mc-uitable__state">{{ t('common.loading') }}</td>
          </tr>
          <tr v-else-if="!rows.length">
            <td :colspan="colCount" class="mc-uitable__state">
              <slot name="empty"><span class="text-ink-3">—</span></slot>
            </td>
          </tr>
          <template v-else>
            <tr
              v-for="(row, index) in rows"
              :key="keyOf(row, index)"
              class="mc-uitable__row"
              :class="{ 'is-clickable': clickable() }"
              :tabindex="clickable() ? 0 : undefined"
              @keydown="onRowKeydown(row, $event, index)"
              @click="onRowClick(row, $event, index)"
            >
              <td
                v-for="c in normColumns"
                :key="c.key"
                class="mc-uitable__cell"
                :class="{ 'is-ellipsis': c.ellipsis }"
                :style="c.align ? { textAlign: c.align } : undefined"
              >
                <slot v-if="slots[c.key]" :name="c.key" :row="row" />
                <template v-else>{{ cellText(row, c.key) }}</template>
              </td>
            </tr>
          </template>
        </tbody>
      </table>
    </div>

    <div v-if="pagination" class="mc-uitable__pager">
      <UiPagination
        :page="pagination.current"
        :page-size="pagination.pageSize"
        :item-count="pagination.total"
        :page-sizes="pageSizes"
        @update:page="onPageChange"
        @update:page-size="onPageSizeChange"
      />
    </div>
  </div>
</template>

<style scoped>
.mc-uitable__scroll {
  width: 100%;
  overflow-x: auto;
}

.mc-uitable__table {
  width: 100%;
  table-layout: fixed;
  /* separate + 0 间距：首尾表头圆角才不会被 collapsed 边框吃掉 */
  border-collapse: separate;
  border-spacing: 0;
  font-size: 13px;
  color: var(--td-text-color-primary);
}

/* 表头回归数据本身：无色带、12px 常规灰字 */
.mc-uitable__head {
  padding: 8px 10px;
  background: var(--td-bg-color-secondarycontainer);
  color: var(--td-text-color-secondary);
  font-weight: 500;
  font-size: 12px;
  letter-spacing: 0.02em;
  text-align: left;
  white-space: nowrap;
  border-bottom: 1px solid var(--mc-hairline);
}

.mc-uitable__head:first-child {
  border-top-left-radius: var(--mc-radius-sm);
}

.mc-uitable__head:last-child {
  border-top-right-radius: var(--mc-radius-sm);
}

.mc-uitable__cell {
  padding: 8px 10px;
  font-variant-numeric: tabular-nums;
  vertical-align: middle;
  overflow-wrap: anywhere;
  border-bottom: 1px solid var(--mc-hairline);
}

.mc-uitable__cell.is-ellipsis {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mc-uitable__row.is-clickable {
  cursor: pointer;
}

.mc-uitable__row:hover .mc-uitable__cell {
  background: var(--td-bg-color-container-hover);
}

.mc-uitable__state {
  padding: 26px 10px;
  text-align: center;
  font-size: 13px;
  color: var(--td-text-color-placeholder);
  border-bottom: 1px solid var(--mc-hairline);
}

.mc-uitable__pager {
  display: flex;
  justify-content: flex-end;
  margin-top: 12px;
}
</style>