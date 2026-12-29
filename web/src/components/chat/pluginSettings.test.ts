import { describe, expect, it } from 'vitest'

import type { Plugin } from '@/types/proto'
import {
  dependentsOf,
  describePermissions,
  filterCounts,
  filterPlugins,
  findPluginByName,
  groupPermissions,
  isHighRiskPerm,
  isRunning,
  needsAttention,
  permGroupOf,
} from './pluginSettings'

function plugin(partial: Partial<Plugin> & { name: string }): Plugin {
  return {
    id: 1,
    version: '1.0.0',
    description: '',
    permissions: [],
    allowedHosts: [],
    engines: {},
    dependencies: [],
    enabled: true,
    globalDisabled: false,
    installedBy: 1,
    createdAt: '',
    ...partial,
  }
}

describe('permGroupOf', () => {
  it('按能力归类', () => {
    expect(permGroupOf('message:read')).toBe('read')
    expect(permGroupOf('conv:read')).toBe('read')
    expect(permGroupOf('conv:write')).toBe('write')
    expect(permGroupOf('data')).toBe('write')
    expect(permGroupOf('ui:page')).toBe('ui')
    expect(permGroupOf('net')).toBe('net')
    expect(permGroupOf('ai')).toBe('net')
  })

  it('未知权限落到 other，不抛错', () => {
    expect(permGroupOf('future:thing')).toBe('other')
  })
})

describe('isHighRiskPerm', () => {
  it('标记代发/写数据/外发能力', () => {
    expect(isHighRiskPerm('message:send')).toBe(true)
    expect(isHighRiskPerm('conv:write')).toBe(true)
    expect(isHighRiskPerm('net')).toBe(true)
    expect(isHighRiskPerm('ai')).toBe(true)
    expect(isHighRiskPerm('message:read')).toBe(false)
    expect(isHighRiskPerm('ui:panel')).toBe(false)
  })
})

describe('groupPermissions', () => {
  it('按固定顺序分组并保留组内声明顺序', () => {
    const grouped = groupPermissions(['net', 'ui:panel', 'message:read', 'message:send'])
    expect(grouped).toEqual([
      { group: 'read', perms: ['message:read'] },
      { group: 'write', perms: ['message:send'] },
      { group: 'ui', perms: ['ui:panel'] },
      { group: 'net', perms: ['net'] },
    ])
  })

  it('空分组不出现', () => {
    expect(groupPermissions(['storage'])).toEqual([{ group: 'net', perms: ['storage'] }])
    expect(groupPermissions([])).toEqual([])
  })
})

describe('describePermissions', () => {
  const labelOf = (perm: string) => `L(${perm})`
  const groupLabelOf = (group: string) => `G(${group})`

  it('按分组分行，高风险追加后缀', () => {
    const text = describePermissions(['message:read', 'message:send', 'net'], labelOf, groupLabelOf, ' ⚠')
    expect(text).toBe(
      ['G(read)：L(message:read)', 'G(write)：L(message:send) ⚠', 'G(net)：L(net) ⚠'].join('\n'),
    )
  })

  it('无权限时为空串', () => {
    expect(describePermissions([], labelOf, groupLabelOf, ' ⚠')).toBe('')
  })
})

describe('isRunning', () => {
  it('站长下架优先于用户启停', () => {
    expect(isRunning(plugin({ name: 'a', enabled: true }))).toBe(true)
    expect(isRunning(plugin({ name: 'a', enabled: false }))).toBe(false)
    expect(isRunning(plugin({ name: 'a', enabled: true, globalDisabled: true }))).toBe(false)
  })
})

describe('needsAttention', () => {
  it('下架或依赖未就绪的停用插件才算需处理', () => {
    const dep = plugin({ name: 'word-count', version: '1.0.0' })
    const user = plugin({ name: 'deps-demo', enabled: false, dependencies: ['word-count@^2'] })
    expect(needsAttention(user, [dep])).toBe(true)
    // 依赖就绪但用户自己停用：这是用户的选择，不该被算成异常
    expect(needsAttention(plugin({ name: 'x', enabled: false }), [])).toBe(false)
    expect(needsAttention(plugin({ name: 'x', globalDisabled: true }), [])).toBe(true)
  })
})

describe('filterPlugins', () => {
  const wordCount = plugin({ name: 'word-count', description: '统计字数', permissions: ['message:read'] })
  const netKit = plugin({
    name: 'weather',
    description: '天气',
    permissions: ['net'],
    allowedHosts: ['api.weather.com'],
  })
  const broken = plugin({ name: 'broken', enabled: false, dependencies: ['word-count@^2'] })
  const all = [wordCount, netKit, broken]

  it('无搜索词时按档位筛选', () => {
    expect(filterPlugins(all, all, '', 'all').map((p) => p.name)).toEqual(['word-count', 'weather', 'broken'])
    expect(filterPlugins(all, all, '', 'enabled').map((p) => p.name)).toEqual(['word-count', 'weather'])
    expect(filterPlugins(all, all, '', 'disabled').map((p) => p.name)).toEqual(['broken'])
    expect(filterPlugins(all, all, '', 'attention').map((p) => p.name)).toEqual(['broken'])
  })

  it('搜索覆盖名称、描述、权限、域名与依赖', () => {
    expect(filterPlugins(all, all, 'word', 'all').map((p) => p.name)).toEqual(['word-count', 'broken'])
    expect(filterPlugins(all, all, '天气', 'all').map((p) => p.name)).toEqual(['weather'])
    expect(filterPlugins(all, all, 'message:read', 'all').map((p) => p.name)).toEqual(['word-count'])
    expect(filterPlugins(all, all, 'weather.com', 'all').map((p) => p.name)).toEqual(['weather'])
  })

  it('大小写与首尾空格不敏感', () => {
    expect(filterPlugins([netKit], [netKit], '  WEATHER  ', 'all')).toHaveLength(1)
    expect(filterPlugins([netKit], [netKit], 'nothing-here', 'all')).toHaveLength(0)
  })

  it('筛选与搜索同时生效', () => {
    expect(filterPlugins(all, all, 'word', 'enabled').map((p) => p.name)).toEqual(['word-count'])
  })

  it('依赖就绪度按全量清单判定，不受搜索过滤影响', () => {
    const installed = [plugin({ name: 'word-count', version: '1.0.0' })]
    const user = plugin({ name: 'deps-demo', enabled: false, dependencies: ['word-count@^1'] })
    // installed 里只有依赖本身，但判定用的是传入的全量清单
    expect(needsAttention(user, installed)).toBe(false)
    expect(needsAttention(user, [])).toBe(true)
  })
})

describe('filterCounts', () => {
  it('四档计数与筛选结果一致', () => {
    const a = plugin({ name: 'a' })
    const b = plugin({ name: 'b', enabled: false })
    const c = plugin({ name: 'c', globalDisabled: true })
    const counts = filterCounts([a, b, c], [a, b, c])
    expect(counts).toEqual({ all: 3, enabled: 1, disabled: 2, attention: 1 })
  })
})

describe('dependentsOf', () => {
  it('列出依赖方与版本约束，排除自己', () => {
    const base = plugin({ name: 'word-count' })
    const user = plugin({ name: 'stats', dependencies: ['word-count@^1.0.0'] })
    const stopped = plugin({ name: 'old', enabled: false, dependencies: ['word-count'] })
    const deps = dependentsOf('word-count', [base, user, stopped])
    expect(deps.map((d) => d.plugin.name)).toEqual(['stats', 'old'])
    expect(deps[0]?.requirement).toBe('^1.0.0')
    expect(deps[0]?.running).toBe(true)
    expect(deps[1]?.running).toBe(false)
  })

  it('无关插件与自身不算依赖方', () => {
    expect(dependentsOf('word-count', [plugin({ name: 'other' })])).toEqual([])
  })
})

describe('findPluginByName', () => {
  it('按名称定位，找不到返回 undefined', () => {
    const list = [plugin({ name: 'a' }), plugin({ name: 'b' })]
    expect(findPluginByName('b', list)?.name).toBe('b')
    expect(findPluginByName('c', list)).toBeUndefined()
  })
})