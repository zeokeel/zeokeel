import { describe, expect, it } from 'vitest'
import { renderHtml } from '../shared/testing.tsx'
import { features } from './index.ts'
import { NavIndexView, navIndexSections } from './NavIndex.tsx'
import type { NavItem } from './types.ts'

const item = (key: string, label: string, order: number): NavItem => ({
  key,
  group: 'app-admin',
  label,
  path: key,
  order,
})

describe('入口页（ADR-140）：带图标和说明的分组卡片，不是一列裸链接', () => {
  const items = [
    item('dsl', 'appAdmin.dsl', 10),
    item('migrations', 'appAdmin.migrations', 20),
    item('roles', 'appRoles.title', 30),
    item('trash', 'trash.title', 40),
    item('secrets', 'secrets.title', 60),
  ]

  it('应用管理的入口按用途分组：定义与版本、数据、访问与集成', () => {
    const sections = navIndexSections('app-admin', items)
    expect(sections.map((s) => s.key)).toEqual(['build', 'data', 'access'])
    expect(sections[0]?.items.map((i) => i.key)).toEqual(['dsl', 'migrations'])
    expect(sections[1]?.items.map((i) => i.key)).toEqual(['trash'])
    expect(sections[2]?.items.map((i) => i.key)).toEqual(['roles', 'secrets'])
  })

  it('其他入口页不分组', () => {
    const sections = navIndexSections('me', [{ ...item('jobs', 'me.jobs', 1), group: 'me' }])
    expect(sections).toHaveLength(1)
    expect(sections[0]?.title).toBeUndefined()
  })

  it('页面标题在卡片外；每个入口是带图标、标题和一句说明的卡片', async () => {
    const html = await renderHtml(
      <NavIndexView title="appAdmin.title" sections={navIndexSections('app-admin', items)} hrefOf={(i) => i.path} />,
    )
    expect(html).toContain('data-zk="page-header"')
    expect(html).toContain('应用管理')
    expect(html.match(/data-zk="nav-entry"/g)?.length).toBe(5)
    expect(html).toContain('定义与版本')
    expect(html).toContain('DSL 编辑器')
    // 说明文字（不只是一个链接名）
    expect(html).toContain('直接编辑应用定义')
    expect(html).not.toContain('ant-list')
  })
  it('平台管理入口页按侧栏六个分组归类；平台的 "角色"、"设置" 不借用应用管理的说明（走查发现）', async () => {
    const pa = (key: string, label: string, order: number): NavItem => ({
      ...item(key, label, order),
      group: 'platform-admin',
    })
    const list = [
      pa('users', 'admin.users', 20),
      pa('roles', 'platformRoles.title', 55),
      pa('models', 'modelsBilling.nav', 56.5),
      pa('settings', 'admin.settings', 80),
    ]
    const sections = navIndexSections('platform-admin', list)
    expect(sections.map((s) => s.key)).toEqual(['org', 'ai', 'system'])
    expect(sections[0]?.title).toBe('shell.section.org')
    const html = await renderHtml(<NavIndexView title="admin.title" sections={sections} hrefOf={(i) => i.path} />)
    expect(html).not.toContain('角色成员与每类数据')
    expect(html).not.toContain('应用名称、外观')
    expect(html).toContain('谁是平台管理员、审计员')
    expect(html).toContain('模型、价目、预算与用量')
  })

  it('平台管理的每个入口都有一句说明和自己的图标（走查：企业机器人卡片没有说明、用齿轮图标）', async () => {
    const list = features.nav.filter((i) => i.group === 'platform-admin')
    expect(list.length).toBeGreaterThan(10)
    const missing: string[] = []
    for (const i of list) {
      const html = await renderHtml(
        <NavIndexView title="admin.title" sections={[{ key: 'all', items: [i] }]} hrefOf={(x) => x.path} />,
      )
      // 名称一行之后紧跟说明一行（没有说明时不渲染）
      const desc = /<span style="display:block[^"]*">[^<]+<\/span><span[^>]*>([^<]+)<\/span>/.exec(html)?.[1] ?? ''
      if (!desc.trim()) missing.push(`${i.key}：没有说明`)
      if (i.key !== 'settings' && html.includes('anticon-setting')) missing.push(`${i.key}：齿轮图标`)
    }
    expect(missing).toEqual([])
  })
})
