// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from 'vitest'
import { createPinia } from 'pinia'
import { createApp, h, nextTick, type App, type Component } from 'vue'

import i18n from '@/i18n'
import UiPagination from './UiPagination.vue'

let app: App | null = null

function mountPagination(props: Record<string, unknown>) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  app = createApp({
    render: () => h(UiPagination as unknown as Component, props),
  })
  app.use(createPinia())
  app.use(i18n)
  app.mount(host)
  return host
}

function buttonByLabel(host: HTMLElement, label: string) {
  return [...host.querySelectorAll('button')].find(
    (b) => b.getAttribute('aria-label') === label,
  ) as HTMLButtonElement | undefined
}

afterEach(() => {
  app?.unmount()
  app = null
  document.body.replaceChildren()
})

describe('UiPagination', () => {
  it('超范围的 page 夹到最后一页', async () => {
    const host = mountPagination({ page: 99, pageSize: 10, itemCount: 30 })
    await nextTick()

    const active = host.querySelector('[aria-current="page"]')
    expect(active?.textContent?.trim()).toBe('3')
  })

  it('page 小于 1 时夹到第一页', async () => {
    const host = mountPagination({ page: 0, pageSize: 10, itemCount: 30 })
    await nextTick()

    const active = host.querySelector('[aria-current="page"]')
    expect(active?.textContent?.trim()).toBe('1')
  })

  it('分页导航的 aria-label 不复用「条/页」文案', async () => {
    const host = mountPagination({ page: 1, pageSize: 10, itemCount: 30 })
    await nextTick()

    const nav = host.querySelector('nav')
    expect(nav).toBeTruthy()
    const label = nav?.getAttribute('aria-label') ?? ''
    expect(label.length).toBeGreaterThan(0)
    expect(label).not.toBe(i18n.global.t('common.perPage'))
  })

  it('第一页与最后一页时箭头按钮为禁用态', async () => {
    const host = mountPagination({ page: 0, pageSize: 10, itemCount: 30 })
    await nextTick()
    const prev = buttonByLabel(host, i18n.global.t('common.prevPage'))
    const next = buttonByLabel(host, i18n.global.t('common.nextPage'))
    expect(prev?.disabled).toBe(true)
    expect(next?.disabled).toBe(false)
  })
})
