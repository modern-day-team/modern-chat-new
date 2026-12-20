import { describe, expect, it } from 'vitest'

import en from './en-US'
import zh from './zh-CN'

/**
 * 中英文案键一致性。
 *
 * AGENTS / 前端技术方案要求「新增文案在 zh-CN 与 en-US 同步加键」，但此前没有任何
 * 检查兜底：漏加一边的键只会在切换语言时安静地回退到基准语言（或直接显示 key），
 * 属于上线后才被用户发现的缺陷。这里用键集合相等把它变成提交前可发现的失败。
 *
 * 只比结构不比文案：允许英文侧留空串（部分文案故意留空由回退语言兜底），
 * 但同一路径两边必须都是字符串或都是分组。
 */
type Dict = { [key: string]: string | Dict }

interface Flattened {
  /** 叶子键路径集合。 */
  leaves: Set<string>
  /** 分组路径集合。 */
  groups: Set<string>
}

function flatten(node: Dict, prefix = '', out: Flattened = { leaves: new Set(), groups: new Set() }): Flattened {
  for (const [key, value] of Object.entries(node)) {
    const path = prefix ? `${prefix}.${key}` : key
    if (typeof value === 'string') {
      out.leaves.add(path)
    } else if (value && typeof value === 'object') {
      out.groups.add(path)
      flatten(value as Dict, path, out)
    }
  }
  return out
}

const sortedDiff = (a: Set<string>, b: Set<string>): string[] => [...a].filter((k) => !b.has(k)).sort()

const zhFlat = flatten(zh as Dict)
const enFlat = flatten(en as Dict)

describe('i18n 文案键一致性', () => {
  it('扁平化结果有效（防止导入形状变化导致空集合对比）', () => {
    expect(zhFlat.leaves.size).toBeGreaterThan(100)
    expect(zhFlat.leaves.has('common.save')).toBe(true)
    expect(enFlat.leaves.has('common.save')).toBe(true)
  })

  it('中文有的键英文都有', () => {
    expect(sortedDiff(zhFlat.leaves, enFlat.leaves)).toEqual([])
  })

  it('英文有的键中文都有', () => {
    expect(sortedDiff(enFlat.leaves, zhFlat.leaves)).toEqual([])
  })

  it('同一路径两边结构一致（不出现一边是分组、一边是字符串）', () => {
    expect(sortedDiff(zhFlat.groups, enFlat.groups)).toEqual([])
    expect(sortedDiff(enFlat.groups, zhFlat.groups)).toEqual([])
  })
})