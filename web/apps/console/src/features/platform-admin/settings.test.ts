import { describe, expect, it } from 'vitest'
import {
  formatSettingValue,
  hasAssistantSettings,
  isReadOnlySetting,
  parseSettingValue,
  roleQuotaRows,
  settingDefaultKey,
  settingRows,
  settingType,
  settingValueLabelKey,
  systemSettingRows,
} from './settings.ts'

describe('站点设置（platform.settings.*，第 15.1.2 节）', () => {
  it('settingRows：只列出规格定义的可编辑设置，未设置的也列出', () => {
    const rows = settingRows({ 'z.custom': { a: 1 }, 'site.name': '平台' })
    const keys = rows.map((r) => r.key)
    expect(keys[0]).toBe('site.name')
    expect(keys).not.toContain('z.custom')
    expect(keys).toContain('quota.bulk_max')
    expect(rows[0]?.set).toBe(true)
    expect(rows.find((r) => r.key === 'quota.bulk_max')?.set).toBe(false)
  })
  it('内部系统键只读，不在可编辑列表中', () => {
    const settings = { deployment_id: '01H', 'dsl.api_group': 'x.example.com', 'pg.last_major_version': 19 }
    expect(settingRows(settings).map((r) => r.key)).not.toContain('deployment_id')
    expect(settingRows(settings).map((r) => r.key)).not.toContain('dsl.api_group')
    expect(settingRows(settings).map((r) => r.key)).not.toContain('pg.last_major_version')
    expect(systemSettingRows(settings).map((r) => r.key)).toEqual([
      'deployment_id',
      'dsl.api_group',
      'pg.last_major_version',
    ])
    expect(isReadOnlySetting('deployment_id')).toBe(true)
    expect(isReadOnlySetting('site.name')).toBe(false)
  })
  it('assistant.*、通知渠道与 MCP 客户端策略由专门页面管理', () => {
    const keys = settingRows({
      'assistant.api_key': '***',
      'notify.channels': [],
      'mcp.client_policy': {},
      'site.name': 'x',
    }).map((r) => r.key)
    expect(keys).not.toContain('assistant.api_key')
    expect(keys).not.toContain('notify.channels')
    expect(keys).not.toContain('mcp.client_policy')
    expect(hasAssistantSettings({ 'assistant.model': 'm' })).toBe(true)
  })
  it('formatSettingValue：按类型显示', () => {
    expect(formatSettingValue('abc', 'string')).toBe('abc')
    expect(formatSettingValue(3, 'number')).toBe('3')
    expect(formatSettingValue({ a: 1 }, 'json')).toBe('{\n  "a": 1\n}')
    expect(formatSettingValue(['image/*', 'application/pdf'], 'stringList')).toBe('image/*、application/pdf')
    expect(formatSettingValue({ minLength: 12 }, 'passwordPolicy')).toBe('12')
    expect(formatSettingValue(undefined, 'string')).toBe('')
  })
  it('parseSettingValue：按类型解析，非法时返回错误', () => {
    expect(parseSettingValue('平台', 'string')).toEqual({ ok: true, value: '平台' })
    expect(parseSettingValue(' ', 'string').ok).toBe(false)
    expect(parseSettingValue(' 12 ', 'integer')).toEqual({ ok: true, value: 12 })
    expect(parseSettingValue(12, 'integer')).toEqual({ ok: true, value: 12 })
    expect(parseSettingValue('1.5', 'integer').ok).toBe(false)
    expect(parseSettingValue('0', 'integer').ok).toBe(false)
    // 网络日志保留天数（ADR-525）：0 表示永久保留，其余不少于 180 天
    expect(parseSettingValue('0', 'logRetentionDays')).toEqual({ ok: true, value: 0 })
    expect(parseSettingValue('180', 'logRetentionDays')).toEqual({ ok: true, value: 180 })
    expect(parseSettingValue('179', 'logRetentionDays').ok).toBe(false)
    expect(parseSettingValue('200.5', 'logRetentionDays').ok).toBe(false)
    // 运行记录保留天数（ADR-527）：0 表示永久保留，其余不少于 30 天
    expect(parseSettingValue('0', 'recordRetentionDays')).toEqual({ ok: true, value: 0 })
    expect(parseSettingValue('30', 'recordRetentionDays')).toEqual({ ok: true, value: 30 })
    expect(parseSettingValue('29', 'recordRetentionDays').ok).toBe(false)
    expect(settingType('retention.records_days')).toBe('recordRetentionDays')
    for (const k of ['audit.retention_days', 'call_log.retention_days', 'agent.activity_retention_days']) {
      expect(settingType(k)).toBe('logRetentionDays')
    }
    expect(parseSettingValue('0.5', 'number')).toEqual({ ok: true, value: 0.5 })
    expect(parseSettingValue('abc', 'number').ok).toBe(false)
    expect(parseSettingValue('8h', 'duration')).toEqual({ ok: true, value: '8h' })
    expect(parseSettingValue('1h30m', 'duration')).toEqual({ ok: true, value: '1h30m' })
    expect(parseSettingValue('8 小时', 'duration').ok).toBe(false)
    expect(parseSettingValue(['a.com', ' b.com ', 'a.com', ''], 'stringList')).toEqual({
      ok: true,
      value: ['a.com', 'b.com'],
    })
    expect(parseSettingValue('12', 'passwordPolicy', { minLength: 10, other: 1 })).toEqual({
      ok: true,
      value: { minLength: 12, other: 1 },
    })
    expect(parseSettingValue('8', 'passwordPolicy').ok).toBe(false)
    expect(parseSettingValue('{"a":1}', 'json')).toEqual({ ok: true, value: { a: 1 } })
    expect(parseSettingValue('{', 'json').ok).toBe(false)
  })
  it('企业分词词典：每行一个词，去空白去重；含空格或超过 32 个字符的词不合法（第 13.2.1 节）', () => {
    expect(settingType('search.custom_words')).toBe('wordList')
    expect(settingRows({}).some((r) => r.key === 'search.custom_words')).toBe(true)
    expect(parseSettingValue('智链云\n 华东大区 \n\n智链云\r\n', 'wordList')).toEqual({
      ok: true,
      value: ['智链云', '华东大区'],
    })
    expect(parseSettingValue('', 'wordList')).toEqual({ ok: true, value: [] })
    expect(parseSettingValue('含 空格', 'wordList').ok).toBe(false)
    expect(parseSettingValue('长'.repeat(33), 'wordList').ok).toBe(false)
    expect(formatSettingValue(['智链云', '华东大区'], 'wordList')).toBe('智链云、华东大区')
    const many = Array.from({ length: 12 }, (_, i) => `词${i}`)
    expect(formatSettingValue(many, 'wordList')).toBe(`${many.slice(0, 10).join('、')} … (12)`)
  })
  it('类型：附件 MIME 白名单为字符串列表', () => {
    expect(settingType('files.mime_allowlist')).toBe('stringList')
    expect(settingType('security.session_idle_timeout')).toBe('duration')
  })
})

describe('站点设置的业务化（走查 G6）', () => {
  it('按角色的导出上限用结构化输入：对象 ↔ 行列表', () => {
    expect(settingType('quota.export_rows_per_day.roles')).toBe('roleQuota')
    const v = { crm: { sales: 5000, manager: 20000 } }
    const rows = roleQuotaRows(v)
    expect(rows).toEqual([
      { app: 'crm', role: 'sales', rows: 5000 },
      { app: 'crm', role: 'manager', rows: 20000 },
    ])
    expect(parseSettingValue(rows, 'roleQuota')).toEqual({ ok: true, value: v })
    expect(parseSettingValue([{ app: 'crm', role: '', rows: 1 }], 'roleQuota').ok).toBe(false)
    expect(parseSettingValue([{ app: 'crm', role: 'x', rows: 0 }], 'roleQuota').ok).toBe(false)
    expect(parseSettingValue([], 'roleQuota')).toEqual({ ok: true, value: {} })
    expect(formatSettingValue(v, 'roleQuota')).toBe('crm · sales：5000；crm · manager：20000')
  })
  it('未设置时给出默认值的说明键', () => {
    expect(settingDefaultKey('security.session_idle_timeout')).toBe(
      'admin.setting.default.security_session_idle_timeout',
    )
  })
})

describe('企业分词词典的编辑标签（走查 L5）', () => {
  it('词表的输入标签写明 "每行一个词"，其他设置为 "值"', () => {
    expect(settingValueLabelKey('wordList')).toBe('admin.setting.words')
    expect(settingValueLabelKey('roleQuota')).toBe('admin.setting.roleQuotaValue')
    expect(settingValueLabelKey('integer')).toBe('admin.setting.value')
  })
})
