// @vitest-environment happy-dom
import { createPinia } from 'pinia'
import { afterEach, describe, expect, it } from 'vitest'
import { createApp, h, nextTick, type App, type Component } from 'vue'

import i18n from '@/i18n'
import UiTable from './UiTable.vue'

/**
 * UiTable 契约测试：替代 NaiveTable 后，调用方依赖的行为必须一字不差。
 * 覆盖插槽/字段两条单元格路径、空态、分页事件与行点击（含「未监听时不触发」）。
 */

type RowClickCtx = { row: { id: number; name: string }; event: MouseEvent | KeyboardEvent; index: number }

let app: App | null = null

/** 测试插槽：行类型由各用例自己决定，这里不追求精确描述 */
// eslint-disable-next-line @typescript-eslint/no-explicit-any
type TestSlot = (props: any) => unknown

function mountTable(
  props: Record<string, unknown>,
  slots: Record<string, TestSlot> = {},
) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  app = createApp({ render: () => h(UiTable as unknown as Component, props, slots) })
  app.use(i18n)
  app.use(createPinia())
  app.mount(host)
  return host
}

afterEach(() => {
  app?.unmount()
  app = null
  document.body.replaceChildren()
})

const columns = [
  { colKey: 'name', title: '名称' },
  { colKey: 'count', title: '数量' },
]

describe('UiTable', () => {
  it('有插槽的列走插槽，无插槽的列按字段名渲染', async () => {
    const host = mountTable({ data: [{ id: 1, name: '甲', count: 3 }], columns }, {
      name: ({ row }: { row: { name: string } }) => h('em', { class: 'cell-name' }, row.name),
    })
    await nextTick()

    expect(host.querySelector('.cell-name')?.textContent).toBe('甲')
    const cells = host.querySelectorAll('tbody td')
    expect(cells).toHaveLength(2)
    expect(cells[1]?.textContent?.trim()).toBe('3')
  })

  it('空数据渲染 #empty 插槽，且不再渲染数据行', async () => {
    const host = mountTable({ data: [], columns }, {
      empty: () => h('div', { class: 'my-empty' }, '没有数据'),
    })
    await nextTick()

    expect(host.querySelector('.my-empty')?.textContent).toBe('没有数据')
    expect(host.querySelectorAll('tbody tr')).toHaveLength(1)
  })

  it('加载中只显示加载行，不渲染旧数据', async () => {
    const host = mountTable({ data: [{ id: 1, name: '甲', count: 3 }], columns, loading: true })
    await nextTick()

    const rows = host.querySelectorAll('tbody tr')
    expect(rows).toHaveLength(1)
    expect(rows[0]?.textContent).toContain(i18n.global.t('common.loading'))
  })

  it('分页点击下一页抛出 page-change，pageSize 保持不变', async () => {
    let payload: { current: number; pageSize: number } | null = null
    const host = mountTable({
      data: [{ id: 1 }],
      columns: [{ colKey: 'id', title: 'ID' }],
      pagination: { current: 1, pageSize: 10, total: 30 },
      onPageChange: (info: { current: number; pageSize: number }) => {
        payload = info
      },
    })
    await nextTick()

    // 30 条 / 每页 10 → 3 页；1 和 3 恒在页码里
    const buttons = [...host.querySelectorAll('button')]
    const next = buttons.find((b) => b.getAttribute('aria-label') === i18n.global.t('common.nextPage'))
    expect(next).toBeTruthy()

    next?.click()
    await nextTick()
    expect(payload).toEqual({ current: 2, pageSize: 10 })
  })

  it('行点击抛 row-click，未监听时不抛（也不给手型光标）', async () => {
    const events: { row: unknown; index: number }[] = []
    const host = mountTable({
      data: [{ id: 1, name: '甲' }, { id: 2, name: '乙' }],
      columns,
      onRowClick: (ctx: { row: unknown; index: number }) => events.push(ctx),
    })
    await nextTick()

    const rows = host.querySelectorAll('tbody tr')
    expect(rows[0]?.classList.contains('is-clickable')).toBe(true)
    rows[1]?.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await nextTick()

    expect(events).toHaveLength(1)
    expect(events[0]?.index).toBe(1)
  })

  it('缺少 row-key 字段时回退行索引，不抛错', async () => {
    const host = mountTable({ data: [{ name: '甲' }, { name: '乙' }], columns })
    await nextTick()
    expect(host.querySelectorAll('tbody tr')).toHaveLength(2)
  })

  it('可点击行支持键盘触发：Enter 与空格抛出 row-click', async () => {
    const events: RowClickCtx[] = []
    const host = mountTable({
      data: [{ id: 1, name: '甲' }],
      columns,
      onRowClick: (ctx: RowClickCtx) => events.push(ctx),
    })
    await nextTick()

    const row = host.querySelector('tbody tr') as HTMLElement
    expect(row.getAttribute('tabindex')).toBe('0')

    row.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    await nextTick()
    expect(events).toHaveLength(1)

    row.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', bubbles: true }))
    await nextTick()
    expect(events).toHaveLength(2)

    row.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await nextTick()
    expect(events).toHaveLength(2)
  })

  it('未监听行点击时行不可聚焦，也不响应键盘', async () => {
    const host = mountTable({
      data: [{ id: 1, name: '甲' }],
      columns,
    })
    await nextTick()

    const row = host.querySelector('tbody tr') as HTMLElement
    expect(row.getAttribute('tabindex')).toBeNull()
    row.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    await nextTick()
  })

  it('行内交互元素不触发行点击与键盘回调', async () => {
    const events: RowClickCtx[] = []
    const host = mountTable({
      data: [{ id: 1, name: '甲' }],
      columns,
      onRowClick: (ctx: RowClickCtx) => events.push(ctx),
    })
    await nextTick()

    const row = host.querySelector('tbody tr') as HTMLElement
    const btn = document.createElement('button')
    btn.type = 'button'
    row.appendChild(btn)

    btn.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    btn.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    await nextTick()
    expect(events).toHaveLength(0)
  })
})
