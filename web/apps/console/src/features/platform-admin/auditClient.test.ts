import { createI18n } from '@zeokeel/i18n'
import { describe, expect, it } from 'vitest'
import { capabilityLabel, channelLabel, clientLabel } from './AuditPage.tsx'

describe('审计 "客户端" 列（ADR-132）', () => {
  it('平台内置客户端显示业务名称，其他客户端显示其标识', async () => {
    const i18n = await createI18n('zh-CN')
    const t = i18n.t.bind(i18n)
    expect(clientLabel(t, 'web-console')).toBe('平台控制台')
    expect(clientLabel(t, 'claude-desktop')).toBe('claude-desktop')
    expect(clientLabel(t, null)).toBe('')
  })

  it('助理电脑、个人助理任务、定时任务、流程、系统都显示业务名称（B6，ADR-354）', async () => {
    const i18n = await createI18n('zh-CN')
    const t = i18n.t.bind(i18n)
    expect(clientLabel(t, 'runtime')).toBe('助理电脑')
    expect(clientLabel(t, 'agent:0193a5c0-0000-7000-8000-00000000e001')).toBe('个人助理')
    expect(clientLabel(t, 'agent:routine:0193a5c0-0000-7000-8000-00000000e001')).toBe('定时任务')
    expect(clientLabel(t, 'workflow:abc')).toBe('流程')
    expect(clientLabel(t, 'system')).toBe('系统')
  })
})

describe('审计 "渠道" 列（B6，ADR-354）', () => {
  it('全部调用通道都有业务名称，不出现英文标识', async () => {
    const i18n = await createI18n('zh-CN')
    const t = i18n.t.bind(i18n)
    const want: Record<string, string> = {
      ui: '界面',
      api: 'API',
      http: 'API',
      mcp: 'MCP',
      assistant: '个人助理',
      agent: '助理任务',
      runtime: '助理电脑',
      workflow: '流程',
      // B9（ADR-369）：微信、浏览器插件、命令行
      wechat: '微信',
      browser: '浏览器插件',
      cli: '命令行',
    }
    for (const [k, v] of Object.entries(want)) expect(channelLabel(t, k), k).toBe(v)
    expect(channelLabel(t, null)).toBe('')
    // 未知通道给出通用说法，不露出英文标识（B9，ADR-369）
    expect(channelLabel(t, 'future')).toBe('其他渠道')
  })
})

describe('审计 "能力" 列（B6，ADR-354）', () => {
  it('可见能力用其标题；助理电脑、浏览器等内部能力用内置业务名称；仍不认识的显示 ID', async () => {
    const i18n = await createI18n('zh-CN')
    const t = i18n.t.bind(i18n)
    const titles = new Map([['crm.customer.create', '新建客户']])
    expect(capabilityLabel(t, titles, 'crm.customer.create')).toBe('新建客户')
    expect(capabilityLabel(t, titles, 'platform.runtime.exec')).toBe('运行命令或脚本')
    expect(capabilityLabel(t, titles, 'platform.browser.navigate')).toBe('浏览器打开网页')
    expect(capabilityLabel(t, titles, 'platform.browser.session.start')).toBe('开始浏览器代操作')
  })
})

describe('审计 "能力" 列不露出能力 ID（B9，ADR-369）', () => {
  it('助理的文件、联网、微信、计费等审计专用能力都有业务名称', async () => {
    const i18n = await createI18n('zh-CN')
    const t = i18n.t.bind(i18n)
    const none = new Map<string, string>()
    const ids = [
      'platform.assistant.file.write',
      'platform.assistant.file.present',
      'platform.assistant.file.edit',
      'platform.assistant.file.migrate',
      'platform.assistant.file.export',
      'platform.assistant.file.download',
      'platform.assistant.web.fetch',
      'platform.assistant.web.search',
      'platform.assistant.wechat.message',
      'platform.assistant.auto_rule.apply',
      'platform.billing.reserve',
      'platform.billing.settle',
      'platform.federation.mine.call',
      'platform.browser.grant',
    ]
    for (const id of ids) {
      const label = capabilityLabel(t, none, id)
      expect(label, id).not.toMatch(/[a-z]+\.[a-z]/)
      expect(label, id).toMatch(/[\u4e00-\u9fff]/)
    }
    expect(capabilityLabel(t, none, 'platform.assistant.file.present')).toBe('助理提交交付文件')
    expect(capabilityLabel(t, none, 'platform.assistant.wechat.message')).toBe('微信收发消息')
  })
  it('仍不认识的能力：按应用名与动作给出通用中文说法', async () => {
    const i18n = await createI18n('zh-CN')
    const t = i18n.t.bind(i18n)
    const none = new Map<string, string>()
    const apps = new Map([['crm', '客户管理']])
    expect(capabilityLabel(t, none, 'crm.lead.create', apps)).toBe('客户管理的新建操作')
    expect(capabilityLabel(t, none, 'crm.lead.archive', apps)).toBe('客户管理的操作')
    expect(capabilityLabel(t, none, 'zzz.lead.query', apps)).toBe('应用的查询操作')
    expect(capabilityLabel(t, none, 'platform.foo.list')).toBe('平台的查询操作')
    // 内置表的中间层（不是一条文案）也给通用说法
    expect(capabilityLabel(t, none, 'platform.browser')).toBe('平台的操作')
    expect(capabilityLabel(t, none, 'x.unknown')).not.toContain('x.unknown')
  })
})
