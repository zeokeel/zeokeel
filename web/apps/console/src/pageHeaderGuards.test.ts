import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

// 页头约定的源码守卫（第 12.10.4 节 PageHeader、ADR-140）：
//   - 页面标题用 PageHeader 放在卡片外，不写在卡片头里（偏好设置、应用设置、高级、站点 "我的待办 / 我的审批"）；
//   - 页头已有主按钮时，行内空状态的新建入口用文字链，不再出现第二个主按钮。
const ROOT = fileURLToPath(new URL('.', import.meta.url))
const read = (p: string) => readFileSync(join(ROOT, p), 'utf8')

describe('页面标题在卡片外（ADR-140）', () => {
  const pages: Array<[string, RegExp]> = [
    ['features/me/PreferencesPage.tsx', /<Card title=\{t\('me\.preferences'\)\}/],
    ['features/app-admin/AppSettingsPage.tsx', /<Card title=\{t\('appSettings\.title'\)\}/],
    ['features/NavIndex.tsx', /<Card title=\{t\(title\)\}/],
    ['features/approvals/ApprovalCenterPage.tsx', /<Card title=\{t\(approvalPageTitle\(tab\)\)\}/],
  ]
  for (const [file, cardTitle] of pages) {
    it(`${file}：用 PageHeader，不把页面标题写在卡片头`, () => {
      const src = read(file)
      expect(src).toContain('<PageHeader')
      expect(src).not.toMatch(cardTitle)
    })
  }
})

describe('登录方式空表格不重复卡片头的新建按钮（ADR-421）', () => {
  it('IdpPage 的空状态只留说明，不再有 empty-create-idp 链接', () => {
    const src = read('features/platform-admin/IdpPage.tsx')
    expect(src).not.toContain('data-action="empty-create-idp"')
    expect(src).toContain('data-action="login-method-create"')
  })
})

describe('行内空状态不重复页头主按钮（ADR-140）', () => {
  for (const file of ['features/platform-admin/DepartmentsPage.tsx', 'features/platform-admin/GroupsPage.tsx']) {
    it(`${file}：空状态的新建入口不是主按钮`, () => {
      const src = read(file)
      const m = /<Button\b[^>]*data-action="empty-create-[^"]+"[^>]*>/.exec(src)
      expect(m?.[0]).toBeDefined()
      expect(m?.[0]).not.toContain('type="primary"')
    })
  }
})

describe('页面内的分区小标题用 SectionTitle（第 12.10.4 节，ADR-480）', () => {
  it('不用 Typography.Title 作卡片、对话框、详情内的小标题（字号 16–20 不一）', () => {
    const files = (dir: string): string[] =>
      readdirSync(join(ROOT, dir), { withFileTypes: true }).flatMap((d) => {
        const p = join(dir, d.name)
        if (d.isDirectory()) return files(p)
        return /\.tsx$/.test(d.name) && !/\.test\.tsx$/.test(d.name) ? [p] : []
      })
    const hits = files('.').filter((f) => /<Typography\.Title\b/.test(read(f)))
    expect(hits).toEqual([])
  })
})

describe('列表布局只有一种（第 12.10.4 节 "列表布局"，ADR-480）', () => {
  it('待办页的分类页签与列表在同一个卡片里（与通知页、审批中心一致），不在卡片外', () => {
    const src = read('features/workbench/TodoCenterPage.tsx')
    const box = src.indexOf('data-zk="todo-center"')
    expect(box).toBeGreaterThan(0)
    expect(src.indexOf('<Tabs')).toBeGreaterThan(box)
  })

  it('管理列表的筛选与表格放在页头下方的卡片里（机器人、流程运行记录与其他管理列表一致）', () => {
    const bots = read('features/bots/BotsPage.tsx')
    expect(bots.indexOf('<Card')).toBeGreaterThan(0)
    expect(bots.indexOf('<Table')).toBeGreaterThan(bots.indexOf('<Card'))
    const runs = read('features/builder/FlowRunsPage.tsx')
    const card = runs.indexOf('<Card data-zk="flow-runs-card"')
    expect(card).toBeGreaterThan(0)
    expect(runs.indexOf('<Toolbar', card)).toBeGreaterThan(card)
    expect(runs.indexOf('<FlowRunsTableView', card)).toBeGreaterThan(card)
  })
})
