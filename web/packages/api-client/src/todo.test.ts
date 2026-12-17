import { describe, expect, it } from 'vitest'
import { dueState, type GlobalSearchHit, groupSearchHits, snippetParts, type TodoItem, todoTarget } from './todo.ts'

const base: TodoItem = {
  id: 't1',
  source: 'approval',
  app: 'crm',
  appName: '客户管理',
  env: 'prod',
  system: null,
  refId: 'task-1',
  title: '大额商机审批',
  summary: '商机审批 · 直属上级',
  link: { app: 'crm', object: 'approval', id: 'inst-1' },
  url: null,
  status: 'open',
  dueAt: null,
  delegatedFrom: null,
  createdAt: '2026-12-10T00:00:00Z',
  updatedAt: '2026-12-10T00:00:00Z',
  doneAt: null,
}

describe('todoTarget', () => {
  it('审批与抄送：按 link 打开站点审批页，测试环境带 env', () => {
    expect(todoTarget(base)).toEqual({ kind: 'link', link: base.link, env: 'prod' })
    expect(todoTarget({ ...base, source: 'cc', env: 'test' })).toEqual({ kind: 'link', link: base.link, env: 'test' })
  })
  it('外部待办：只接受 http(s) 地址', () => {
    const ext = { ...base, source: 'external' as const, app: null, system: 'erp', link: null }
    expect(todoTarget({ ...ext, url: 'https://erp.example.com/po/1' })).toEqual({
      kind: 'external',
      url: 'https://erp.example.com/po/1',
    })
    expect(todoTarget({ ...ext, url: 'javascript:alert(1)' })).toBeNull()
    expect(todoTarget({ ...ext, url: null })).toBeNull()
  })
  it('没有链接时为空', () => {
    expect(todoTarget({ ...base, link: null })).toBeNull()
  })
})

describe('dueState', () => {
  const now = Date.parse('2026-12-10T08:00:00Z')
  it('已过期、24 小时内到期、无或较远', () => {
    expect(dueState('2026-12-10T07:00:00Z', now)).toBe('overdue')
    expect(dueState('2026-12-10T20:00:00Z', now)).toBe('soon')
    expect(dueState('2026-12-20T00:00:00Z', now)).toBe('later')
    expect(dueState(null, now)).toBe('none')
    expect(dueState('坏的时间', now)).toBe('none')
  })
})

describe('snippetParts', () => {
  it('按【】拆出命中词，括号本身不保留', () => {
    expect(snippetParts('华东区服务器【采购】合同【采购】')).toEqual([
      { text: '华东区服务器', hit: false },
      { text: '采购', hit: true },
      { text: '合同', hit: false },
      { text: '采购', hit: true },
    ])
  })
  it('没有命中标记或括号不成对时按原文', () => {
    expect(snippetParts('普通文本')).toEqual([{ text: '普通文本', hit: false }])
    expect(snippetParts('前【未闭合')).toEqual([{ text: '前【未闭合', hit: false }])
    expect(snippetParts('')).toEqual([])
  })
})

describe('groupSearchHits', () => {
  const hit = (app: string, appTitle: string, id: string, score: number): GlobalSearchHit => ({
    app,
    appTitle,
    object: 'contract',
    objectTitle: '合同',
    id,
    title: id,
    snippet: '',
    score,
  })
  it('按应用分组，组的顺序取组内最高分（结果已按分数排序），组内保持顺序', () => {
    const groups = groupSearchHits([
      hit('crm', '客户管理', 'a', 0.9),
      hit('oa', '办公', 'b', 0.5),
      hit('crm', '客户管理', 'c', 0.3),
    ])
    expect(groups.map((g) => g.app)).toEqual(['crm', 'oa'])
    expect(groups[0]?.title).toBe('客户管理')
    expect(groups[0]?.hits.map((h) => h.id)).toEqual(['a', 'c'])
  })
  it('没有应用名时用 key', () => {
    expect(groupSearchHits([hit('crm', '', 'a', 1)])[0]?.title).toBe('crm')
  })
})
