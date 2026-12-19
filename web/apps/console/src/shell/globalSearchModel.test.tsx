import type { GlobalSearchHit } from '@zeokeel/api-client'
import { normalizePermissions } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../shared/testing.tsx'
import { appHref } from './GlobalSearch.tsx'
import {
  askHref,
  askValue,
  conversationHref,
  conversationSearchEnabled,
  firstSearchValue,
  hitPath,
  recordSearchAvailable,
  recordSearchEnabled,
  recordSnippet,
  SnippetText,
  searchPages,
  takeAsk,
} from './globalSearchModel.tsx'

const hit: GlobalSearchHit = {
  app: 'crm',
  appTitle: '客户管理',
  object: 'contract',
  objectTitle: '合同',
  id: 'r-1',
  title: '服务器采购合同',
  snippet: '华东区服务器【采购】',
  score: 1,
}

describe('全局搜索记录（ADR-094）', () => {
  it('至少两个字才搜索记录', () => {
    expect(recordSearchEnabled(' 采 ')).toBe(false)
    expect(recordSearchEnabled('采购')).toBe(true)
  })
  it('部署没有开启全文检索（没有 platform.search）时不请求，避免每次输入都 404（r8 复走查）', () => {
    expect(recordSearchAvailable(new Set(['platform.search']))).toBe(true)
    expect(recordSearchAvailable(new Set(['platform.app.list']))).toBe(false)
    expect(recordSearchAvailable(undefined)).toBe(false)
  })
  it('命中记录打开应用站点的记录详情；不合法的对象名不给链接', () => {
    expect(hitPath(hit)).toBe('/a/crm/objects/contract/r-1')
    expect(hitPath({ ...hit, object: '../x' })).toBeUndefined()
  })
  it('命中片段用 <mark> 标出，HTML 按纯文本显示', async () => {
    const html = await renderHtml(<SnippetText text="<b>华东</b>【采购】合同" />)
    expect(html).toContain('&lt;b&gt;华东&lt;/b&gt;')
    expect(html).toContain('<mark>采购</mark>')
    expect(html).not.toContain('【')
  })
})

describe('回车打开第一项', () => {
  it('按下拉顺序：应用、记录、模板（记录在模板之前，不被挤出可视区域）', () => {
    expect(firstSearchValue(['crm'], ['expense'], [hit])).toBe('app:crm')
    expect(firstSearchValue([], ['expense'], [hit])).toBe('rec:/a/crm/objects/contract/r-1')
    expect(firstSearchValue([], ['expense'], [])).toBe('tpl:expense')
  })
  it('没有可打开的项时为空', () => {
    expect(firstSearchValue([], [], [{ ...hit, object: '../x' }])).toBeUndefined()
  })
  it('对话排在应用之后、记录之前（侧栏只有这一个搜索，ADR-424）', () => {
    expect(firstSearchValue(['crm'], [], [hit], ['c1'])).toBe('app:crm')
    expect(firstSearchValue([], ['expense'], [hit], ['c1'])).toBe('cnv:c1')
    expect(firstSearchValue([], [], [], [])).toBeUndefined()
  })
})

describe('对话结果（ADR-424）', () => {
  it('对话的去处是 /assistant/c/<id>（编码）', () => {
    expect(conversationHref('c 1')).toBe('/assistant/c/c%201')
  })
  it('至少 1 个字就搜对话（标题短，按包含匹配）', () => {
    expect(conversationSearchEnabled(' ')).toBe(false)
    expect(conversationSearchEnabled('周')).toBe(true)
  })
})

describe('appHref：搜索结果中应用的目标（构建入口按 apps[].develop，ADR-232）', () => {
  const building = {
    key: 'crm',
    name: 'CRM',
    status: 'active',
    hasDraft: false,
    myAccess: { prod: true, test: true, admin: false },
  }
  it('开发者打开构建中的应用进入工作室', () => {
    expect(appHref(building, normalizePermissions({ apps: [{ key: 'crm', develop: true }] }))).toBe('/studio/crm')
  })
  it('只有业务管理员或终端用户进入应用站点', () => {
    expect(appHref(building, normalizePermissions({ apps: [{ key: 'crm', manage: true }] }))).toBe('/a/crm')
    expect(appHref(building, normalizePermissions({}))).toBe('/a/crm')
  })
})

describe('搜索框直接问助理（P2-7，ADR-263）', () => {
  it('能用助理时，下拉末尾加 "问助理"，打开 AI 工作台并把问题填入输入框', () => {
    expect(askValue('  上周新增的客户 ')).toBe('ask:上周新增的客户')
    expect(askValue('   ')).toBeUndefined()
    expect(askHref('上周新增的客户')).toBe(
      '/assistant?ask=%E4%B8%8A%E5%91%A8%E6%96%B0%E5%A2%9E%E7%9A%84%E5%AE%A2%E6%88%B7',
    )
  })
  it('只读一次 ask 参数：返回预填文本与去掉参数后的查询串', () => {
    expect(takeAsk('?ask=%E6%9F%A5%E5%AE%A2%E6%88%B7&x=1')).toEqual({ text: '查客户', rest: '?x=1' })
    expect(takeAsk('?x=1')).toBeUndefined()
    expect(takeAsk('?ask=')).toBeUndefined()
  })
})

describe('recordSnippet（搜索记录第二行摘要）', () => {
  it('摘要与标题相同（收尾空白、大小写不敏感）时不重复显示；不同则保留；空白摘要不显示', () => {
    expect(recordSnippet({ title: '评审批测试客户-甲', snippet: '评审批测试客户-甲' })).toBeUndefined()
    expect(recordSnippet({ title: 'Acme', snippet: ' acme ' })).toBeUndefined()
    expect(recordSnippet({ title: '客户', snippet: '联系人是张三' })).toBe('联系人是张三')
    expect(recordSnippet({ title: '客户', snippet: '   ' })).toBeUndefined()
    expect(recordSnippet({ title: '客户' })).toBeUndefined()
  })
})

describe('功能页结果（ADR-489）', () => {
  const pages = [
    { key: 'models', label: '模型与计费', desc: '模型接入、价目与用量', href: '/admin/models' },
    { key: 'audit', label: '审计查询', desc: '谁在什么时候做了什么', href: '/admin/audit' },
    { key: 'me-security', label: '安全设置', href: '/me/security' },
  ]
  it('按名称与说明包含匹配，不分大小写；空输入不出结果', () => {
    expect(searchPages('价目', pages).map((p) => p.key)).toEqual(['models'])
    expect(searchPages('审计', pages).map((p) => p.key)).toEqual(['audit'])
    expect(searchPages('  ', pages)).toEqual([])
  })
  it('名称命中排在说明命中之前，同一路径只出现一次', () => {
    const dup = [...pages, { key: 'billing', label: '计费与用量', href: '/admin/models' }]
    expect(searchPages('计费', dup).map((p) => p.key)).toEqual(['models'])
    const two = [
      { key: 'a', label: '用户', desc: '账号与离职', href: '/admin/users' },
      { key: 'b', label: '离职交接', href: '/admin/handover' },
    ]
    expect(searchPages('离职', two).map((p) => p.key)).toEqual(['b', 'a'])
  })
  it('回车时功能页排在应用之后、对话之前', () => {
    expect(firstSearchValue([], [], [], [], ['/admin/models'])).toBe('nav:/admin/models')
    expect(firstSearchValue(['crm'], [], [], [], ['/admin/models'])).toBe('app:crm')
  })
})
