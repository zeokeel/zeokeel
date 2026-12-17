import { describe, expect, it } from 'vitest'
import type { NavItem } from '../features/types.ts'
import {
  ADMIN_SECTION_DEFS,
  adminNavSections,
  adminSectionLabel,
  adminSections,
  isPortalUser,
  sidebarContext,
  withOpenSection,
} from './consoleNav.ts'

const admin = (key: string, order: number): NavItem => ({
  key,
  group: 'platform-admin',
  label: key,
  path: `/admin/${key}`,
  order,
})

describe('isPortalUser：精简门户（第 12.11.2 节，按平台权限集，ADR-229、232）', () => {
  it('有构建入口（build）或任一平台管理入口（admin.*）时看到完整控制台', () => {
    expect(isPortalUser({ abilities: ['build'] })).toBe(false)
    expect(isPortalUser({ abilities: ['admin.audit', 'admin.billing'] })).toBe(false)
    expect(isPortalUser({ abilities: ['admin.users'] })).toBe(false)
  })
  it('只有个人设置能力（me.*）的用户为门户；某应用的负责人 / 业务管理员同样按员工处理', () => {
    expect(isPortalUser({ abilities: [] })).toBe(true)
    expect(isPortalUser({ abilities: ['me.mcp', 'me.tokens'] })).toBe(true)
  })
  it('个人助理可用时终端用户不再是精简门户（主导航出现「助理」，第 20.6.2 节）', () => {
    expect(isPortalUser({ abilities: [], hasAssistant: true })).toBe(false)
    expect(isPortalUser({ abilities: [], hasAssistant: false })).toBe(true)
  })
})

describe('adminSections：平台管理分组（第 12.11.1 节，ADR-421）', () => {
  it('按 成员与权限、业务应用、登录方式、连接器与机器人、开放接口、AI 助理、审计与系统 归类并保持顺序（用户追加 3）', () => {
    const items = [
      admin('apps', 10),
      admin('users', 20),
      admin('departments', 30),
      admin('groups', 35),
      admin('login-methods', 40),
      admin('oauth-clients', 50),
      admin('connector-catalog', 51),
      admin('bots', 52),
      admin('federation', 53),
      admin('mcp', 54),
      admin('roles', 55),
      admin('models', 56),
      admin('browser', 57),
      admin('audit', 60),
      admin('jobs', 70),
      admin('settings', 80),
      admin('runtime', 82),
      admin('system', 90),
      admin('skills', 59),
    ]
    const s = adminSections(items)
    expect(s.map((x) => x.key)).toEqual(['org', 'apps', 'login', 'integration', 'open', 'ai', 'system'])
    expect(s[0]?.items.map((i) => i.key)).toEqual(['users', 'departments', 'groups', 'roles'])
    expect(s[2]?.items.map((i) => i.key)).toEqual(['login-methods'])
    // 连接器与机器人：连接器目录、外部服务、企业机器人
    expect(s[3]?.items.map((i) => i.key)).toEqual(['connector-catalog', 'federation', 'bots'])
    // 开放接口：第三方系统授权、在其他 AI 工具中使用
    expect(s[4]?.items.map((i) => i.key)).toEqual(['oauth-clients', 'mcp'])
    // 组内按分组定义的顺序（与侧栏一致），不按各功能的 order
    expect(s[5]?.items.map((i) => i.key)).toEqual(['models', 'skills', 'runtime', 'browser'])
    expect(s[6]?.items.map((i) => i.key)).toEqual(['audit', 'jobs', 'settings', 'system'])
  })
  it('岗位与职级、离职交接、公司属于成员与权限；工作日历与公告在审计与系统', () => {
    const s = adminSections([
      admin('users', 20),
      admin('companies', 31),
      admin('positions', 32),
      admin('handover', 37),
      admin('calendars', 38),
      admin('announce', 85),
    ])
    expect(s.map((x) => x.key)).toEqual(['org', 'system'])
    expect(s[0]?.items.map((i) => i.key)).toEqual(['users', 'companies', 'positions', 'handover'])
    expect(s[1]?.items.map((i) => i.key)).toEqual(['announce', 'calendars'])
  })
  it('AI：模型与计费、助理设置、技能、运行环境、浏览器、定时任务', () => {
    const s = adminSections([
      admin('models', 56),
      admin('assistant', 57),
      admin('routines', 57.5),
      admin('skills', 59),
      admin('runtime', 59.2),
      admin('browser', 59.4),
    ])
    expect(s.map((x) => x.key)).toEqual(['ai'])
  })
  it('不再有旧的 身份源 / 企业应用 / AI 模型 / 计费 / 部门用量 导航项（并入登录方式、模型与计费）', () => {
    const s = adminSections([
      admin('idp', 40),
      admin('enterprise-apps', 40),
      admin('ai', 58),
      admin('billing', 58.2),
      admin('usage', 58.4),
    ])
    // 未知项归入审计与系统（旧键不应再出现在导航里，见 routes 测试）
    expect(s.map((x) => x.key)).toEqual(['system'])
  })
  it('未知项归入审计与系统；空分组省略', () => {
    const s = adminSections([admin('foo', 1)])
    expect(s.map((x) => x.key)).toEqual(['system'])
  })
})

describe('adminSectionLabel：分组只有一个可见项时显示该项名称（ADR-209）', () => {
  it('多项分组用分组名；单项分组用项名称（分级管理员只看到 Skill 时不再显示成分组名）', () => {
    const [multi] = adminSections([admin('models', 56), admin('skills', 59)])
    expect(multi && adminSectionLabel(multi)).toBe('shell.section.ai')
    const [single] = adminSections([{ ...admin('skills', 59), label: 'skillsAdmin.title' }])
    expect(single && adminSectionLabel(single)).toBe('skillsAdmin.title')
  })
  it('模型与计费、助理设置归入 AI 分组', () => {
    const s = adminSections([admin('assistant', 57), admin('models', 56)])
    expect(s.map((x) => x.key)).toEqual(['ai'])
  })
})

describe('sidebarContext', () => {
  it('构建工作室、个人设置与主导航', () => {
    expect(sidebarContext('/studio/crm/model')).toEqual({ kind: 'studio', app: 'crm' })
    expect(sidebarContext('/studio/crm')).toEqual({ kind: 'studio', app: 'crm' })
    expect(sidebarContext('/me/security')).toEqual({ kind: 'me' })
    expect(sidebarContext('/me')).toEqual({ kind: 'me' })
    expect(sidebarContext('/')).toEqual({ kind: 'main' })
    expect(sidebarContext('/admin/users')).toEqual({ kind: 'main' })
    expect(sidebarContext('/media')).toEqual({ kind: 'main' })
  })
})

describe('withOpenSection：侧栏自动展开当前分组', () => {
  it('当前分组加入展开列表；已展开时不重复；没有当前分组时保持原样', () => {
    expect(withOpenSection([], 'section:audit')).toEqual(['section:audit'])
    expect(withOpenSection(['section:org'], 'section:audit')).toEqual(['section:org', 'section:audit'])
    expect(withOpenSection(['section:audit'], 'section:audit')).toEqual(['section:audit'])
    expect(withOpenSection(['section:org'], undefined)).toEqual(['section:org'])
  })
})

describe('ADMIN_SECTION_DEFS：管理分组的纯数据定义（供统一外壳渲染，ADR-421）', () => {
  it('七组、顺序固定，每组有显示名键与导航键清单（用户追加 3）', () => {
    expect(ADMIN_SECTION_DEFS.map((d) => d.section)).toEqual([
      'org',
      'apps',
      'login',
      'integration',
      'open',
      'ai',
      'system',
    ])
    for (const d of ADMIN_SECTION_DEFS) expect(d.label).toBe(`shell.section.${d.section}`)
    expect(ADMIN_SECTION_DEFS.find((d) => d.section === 'org')?.items).toEqual([
      'users',
      'departments',
      'companies',
      'positions',
      'groups',
      'roles',
      'handover',
    ])
    expect(ADMIN_SECTION_DEFS.find((d) => d.section === 'login')?.items).toEqual(['login-methods'])
    expect(ADMIN_SECTION_DEFS.find((d) => d.section === 'integration')?.items).toEqual([
      'connector-catalog',
      'federation',
      'bots',
    ])
    expect(ADMIN_SECTION_DEFS.find((d) => d.section === 'open')?.items).toEqual(['oauth-clients', 'mcp', 'api-tokens'])
    expect(ADMIN_SECTION_DEFS.find((d) => d.section === 'ai')?.items).toEqual([
      'models',
      'assistant',
      'skills',
      'runtime',
      'browser',
      'routines',
    ])
    const all = ADMIN_SECTION_DEFS.flatMap((d) => d.items)
    expect(new Set(all).size).toBe(all.length)
  })
  it('adminNavSections：把可见导航项装进 {section, label, items}，组内按定义顺序，空组省略', () => {
    const s = adminNavSections([admin('runtime', 59.2), admin('models', 56.5), admin('users', 20)])
    expect(s).toEqual([
      { section: 'org', label: 'shell.section.org', items: [admin('users', 20)] },
      { section: 'ai', label: 'shell.section.ai', items: [admin('models', 56.5), admin('runtime', 59.2)] },
    ])
  })
  it('定义之外的导航项归入审计与系统末尾', () => {
    const s = adminNavSections([admin('foo', 1), admin('audit', 60)])
    expect(s).toEqual([
      { section: 'system', label: 'shell.section.system', items: [admin('audit', 60), admin('foo', 1)] },
    ])
  })
})
