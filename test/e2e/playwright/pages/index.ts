// 页面对象：只依赖用户可见的文案（zh-CN，web/packages/i18n）、表单标签与 data-action / data-transition /
// data-status 等稳定属性，不依赖 antd 的内部类名（Modal、Drawer 等容器除外）。
import { expect, type Locator, type Page } from '@playwright/test'

const enc = encodeURIComponent

/** /login（第 9.2.1 节）。 */
export class LoginPage {
  constructor(readonly page: Page) {}

  async goto(next?: string): Promise<void> {
    await this.page.goto(next ? `/login?returnTo=${enc(next)}` : '/login')
  }

  async login(username: string, password: string): Promise<void> {
    await this.page.getByLabel('用户名').fill(username)
    await this.page.getByLabel('密码').fill(password)
    await this.page.getByRole('button', { name: /登\s*录/ }).click()
    await expect(this.page).not.toHaveURL(/\/login(\?|$)/)
  }

  error(): Locator {
    return this.page.getByRole('alert')
  }
}

/**
 * 等待弹层（下拉菜单等）的出现动画结束。antd 下拉菜单出现时有缩放动画，负载高时 Playwright 可能在动画中途
 * 判定菜单项 "稳定" 并滚动页面，弹层随后按新的滚动位置重新对齐，mousedown 与 mouseup 落在不同菜单项上，
 * 点击不触发任何菜单项（曾表现为 "退出登录" 没有发出请求，停留在原页面）。
 */
export async function settled(target: Locator): Promise<void> {
  await expect(target).toBeVisible()
  await expect
    .poll(() =>
      target.evaluate((el) => {
        const popup = el.closest('.ant-dropdown, .ant-popover, [role="dialog"]') ?? el
        return popup.getAnimations({ subtree: true }).filter((a) => a.playState === 'running').length
      }),
    )
    .toBe(0)
}

/** 平台框架（统一外壳的左侧栏，ADR-424）。 */
export class Shell {
  constructor(readonly page: Page) {}

  async expectUser(displayName: string): Promise<void> {
    // 没有顶栏：头像与姓名在侧栏底部（ADR-424）
    await expect(this.page.locator('[data-zk="sidebar-dock"]').getByText(displayName)).toBeVisible()
  }

  /** 打开用户菜单：侧栏底部的头像按钮（.zk-user-button，第 12.11 节、ADR-424；应用站点同一外壳）。 */
  async openUserMenu(): Promise<void> {
    await this.page
      .getByRole('button', { name: '用户菜单' })
      .or(this.page.locator('button.zk-user-button'))
      .first()
      .click()
  }

  async logout(): Promise<void> {
    await this.openUserMenu()
    const item = this.page.getByRole('menuitem', { name: '退出登录' })
    await settled(item)
    await item.click()
    await expect(this.page).toHaveURL(/\/login/)
  }

  /** 退出后以另一个用户登录，并打开 path。 */
  async switchUser(username: string, password: string, path = '/'): Promise<void> {
    await this.logout()
    const login = new LoginPage(this.page)
    await login.login(username, password)
    await this.page.goto(path)
  }
}

/** 我的应用（/apps）。第八轮取消工作台（ADR-440）后 `/` 跳到 AI 首页，应用列表在 "全部应用" 页。 */
export class HomePage {
  constructor(readonly page: Page) {}

  async goto(): Promise<void> {
    await this.page.goto('/apps')
  }

  /** "我的应用" 页（第 12.11.2 节）。 */
  myApps(): Locator {
    return this.page.locator('[data-page="my-apps"]')
  }

  /** 应用卡片上的 "打开"（进入应用站点 /a/:app）。 */
  appLink(name: string): Locator {
    return this.myApps().getByRole('link', { name: `打开 ${name}`, exact: true })
  }

  /** 打开应用站点：在 "全部应用" 按标识搜索后打开（共用部署上应用较多）。 */
  async openApp(name: string, key: string): Promise<void> {
    await this.goto()
    await this.page.getByRole('searchbox', { name: '按名称或标识搜索' }).fill(key)
    await this.page.getByRole('link', { name: `打开 ${name}`, exact: true }).click()
  }

  /** 新建应用的界面入口（data-action="create-app"）；尚未提供时返回 false。 */
  async hasCreateAppUi(): Promise<boolean> {
    await this.page.goto('/admin/apps')
    return (await this.page.locator('[data-action="create-app"]').count()) > 0
  }

  /**
   * 从模板新建应用（第 6.19.1 节）。v2 起 platform.app.create 为 medium、无需人工确认（ADR-023，第 10.13 节）。
   * 界面入口存在时走 /admin/apps 的新建对话框；否则在浏览器会话中直接调用 platform.app.create。
   */
  async createAppFromTemplate(key: string, name: string, template: string): Promise<'ui' | 'call'> {
    if (await this.hasCreateAppUi()) {
      await this.page.locator('[data-action="create-app"]').click()
      const dialog = this.page.getByRole('dialog').filter({ has: this.page.getByLabel(/应用标识|key/i) })
      await dialog.getByLabel(/应用标识|key/i).fill(key)
      await dialog.getByLabel(/应用名称|名称/).fill(name)
      const tpl = dialog.getByLabel(/模板/)
      if ((await tpl.getAttribute('role')) === 'combobox') {
        await tpl.click()
        await this.page.getByRole('option', { name: new RegExp(template, 'i') }).click()
      } else if (template) {
        await tpl.fill(template)
      }
      await dialog.getByRole('button', { name: /创\s*建|提\s*交|确\s*定/ }).click()
      await expect(dialog).toBeHidden()
      return 'ui'
    }
    const r = await callInPage(this.page, 'platform.app.create', { key, name, template })
    expect(r.status, JSON.stringify(r.body)).toBe(200)
    return 'call'
  }
}

/** 在当前页面的会话中调用能力（用于界面尚未提供入口的步骤与权限断言）。 */
export async function callInPage(
  page: Page,
  capability: string,
  args: Record<string, unknown> = {},
): Promise<{ status: number; body: unknown }> {
  return page.evaluate(
    async ({ capability, args }) => {
      const res = await fetch(`/api/call/${capability}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
        credentials: 'same-origin',
        body: JSON.stringify(args),
      })
      const text = await res.text()
      let body: unknown = text
      try {
        body = JSON.parse(text)
      } catch {}
      return { status: res.status, body }
    },
    { capability, args },
  )
}

/** /a/:app/objects/:object：对象列表（应用站点，第 12.2 节）。 */
export class ObjectListPage {
  constructor(
    readonly page: Page,
    readonly app: string,
    readonly object: string,
  ) {}

  async goto(): Promise<void> {
    await this.page.goto(`/a/${enc(this.app)}/objects/${enc(this.object)}`)
    await expect(this.table()).toBeVisible()
  }

  table(): Locator {
    return this.page.getByRole('table')
  }

  rows(): Locator {
    return this.table().locator('tbody tr.ant-table-row')
  }

  row(text: string): Locator {
    return this.rows().filter({ hasText: text })
  }

  columnHeader(title: string): Locator {
    return this.table().getByRole('columnheader', { name: title })
  }

  async create(): Promise<RecordFormPage> {
    await this.page.locator('[data-action="create"]').click()
    await expect(this.page).toHaveURL(new RegExp(`/objects/${this.object}/new$`))
    return new RecordFormPage(this.page)
  }

  async open(text: string): Promise<RecordDetailPage> {
    await this.row(text).click()
    await expect(this.page).toHaveURL(new RegExp(`/objects/${this.object}/[^/]+$`))
    return new RecordDetailPage(this.page)
  }
}

/** 新建 / 编辑表单（RecordForm）。 */
export class RecordFormPage {
  constructor(
    readonly page: Page,
    readonly root: Locator = page.locator('body'),
  ) {}

  /** 表单控件（排除同名的表头等非输入元素）。 */
  field(label: string): Locator {
    return this.root.getByLabel(label, { exact: true }).and(this.page.locator('input, textarea'))
  }

  item(label: string): Locator {
    return this.root.locator('.ant-form-item').filter({ has: this.page.getByText(label, { exact: true }) })
  }

  async fill(label: string, value: string): Promise<void> {
    const f = this.field(label)
    await f.fill(value)
  }

  /** 附件字段：选择本地文件，等待上传完成（第 13.1.3 节）。 */
  async upload(label: string, file: { name: string; mimeType: string; buffer: Buffer }): Promise<void> {
    await this.item(label).locator('input[type="file"]').setInputFiles(file)
    // 上传中 antd 已显示文件名；等上传完成（字段值写入文件 ID）后的 done 状态，避免提交时还没有值
    await expect(this.item(label).locator('.ant-upload-list-item-done').filter({ hasText: file.name })).toBeVisible()
  }

  async submit(): Promise<void> {
    await this.root.locator('[data-action="submit"]').click()
  }

  errorSummary(): Locator {
    return this.root.locator('[data-role="error-summary"]')
  }
}

/** /a/:app/objects/:object/:id：记录详情。 */
export class RecordDetailPage {
  constructor(readonly page: Page) {}

  async goto(app: string, object: string, id: string): Promise<void> {
    await this.page.goto(`/a/${enc(app)}/objects/${enc(object)}/${enc(id)}`)
  }

  /** 详情页标题（PageHeader 的 h1，第 12.10.4 节）。 */
  title(): Locator {
    return this.page.locator('[data-zk="page-header"] h1')
  }

  transition(name: string): Locator {
    return this.page.locator(`[data-transition="${name}"]`)
  }

  /** 内容区的错误态（如 404：记录不存在或无权访问）：按语义 role="alert" 定位（ErrorState，ADR-130）。 */
  error(): Locator {
    return this.page.locator('main').getByRole('alert')
  }

  /** 详情中某个字段的显示值所在区域。 */
  value(label: string): Locator {
    return this.page.locator('.ant-descriptions-item, .ant-descriptions-row').filter({ hasText: label }).first()
  }

  lockedNotice(): Locator {
    return this.page.locator('.ant-alert-info')
  }

  /** 执行需要对话框的流转（requiredFields / input）。 */
  async runTransition(name: string, fill?: (form: RecordFormPage) => Promise<void>): Promise<void> {
    await this.transition(name).click()
    if (fill) {
      const dialog = this.page.getByRole('dialog')
      await fill(new RecordFormPage(this.page, dialog))
      // 确定按钮的文字是流转名（如 "赢单"），取对话框的主按钮
      await dialog.locator('.ant-modal-footer .ant-btn-primary').click()
      await expect(dialog).toBeHidden()
    }
  }
}

/** 日期控件：输入后回车。 */
export async function fillDate(form: RecordFormPage, label: string, value: string): Promise<void> {
  const f = form.field(label)
  await f.click()
  await f.fill(value)
  await f.press('Enter')
}

/** 确认面板（/confirm/:id 与 428 对话框共用，第 12.4 节）。 */
export class ConfirmPanel {
  constructor(
    readonly page: Page,
    readonly root: Locator,
  ) {}

  approveButton(): Locator {
    return this.root.locator('[data-action="approve"]')
  }

  rejectButton(): Locator {
    return this.root.locator('[data-action="reject"]')
  }

  status(): Locator {
    return this.root.locator('[data-status]')
  }

  async approve(): Promise<void> {
    await this.approveButton().click()
  }

  async expectStatus(status: 'pending' | 'approved' | 'executed' | 'rejected' | 'expired' | 'failed'): Promise<void> {
    await expect(this.status()).toHaveAttribute('data-status', status)
  }

  param(title: string): Locator {
    return this.root.getByRole('row').filter({ hasText: title })
  }
}

/** /confirm/:id。 */
export class ConfirmPage {
  readonly panel: ConfirmPanel

  constructor(readonly page: Page) {
    this.panel = new ConfirmPanel(page, page.locator('.zk-auth-card').filter({ hasText: '确认操作' }))
  }

  async goto(idOrUrl: string): Promise<void> {
    const path = idOrUrl.includes('/confirm/') ? new URL(idOrUrl, 'http://x').pathname : `/confirm/${enc(idOrUrl)}`
    await this.page.goto(path)
    await expect(this.panel.status()).toBeVisible()
  }
}

/** 428 时弹出的确认对话框。 */
export function confirmDialog(page: Page): ConfirmPanel {
  return new ConfirmPanel(page, page.getByRole('dialog').filter({ hasText: '确认操作' }))
}

/** /consent/:id：OAuth 授权页（第 12.4.1 节）。 */
export class ConsentPage {
  constructor(readonly page: Page) {}

  card(): Locator {
    return this.page.locator('.zk-auth-card').filter({ hasText: '授权访问' })
  }

  async approve(): Promise<void> {
    await this.card()
      .getByRole('button', { name: /允\s*许/ })
      .click()
  }

  scope(name: string): Locator {
    return this.card().getByText(name, { exact: true })
  }
}

/** /studio/:app/advanced/dsl：DSL 编辑器与发布（第 12.5 节）。 */
export class DslEditorPage {
  constructor(
    readonly page: Page,
    readonly app: string,
  ) {}

  async goto(): Promise<void> {
    await this.page.goto(`/studio/${enc(this.app)}/advanced/dsl`)
    await expect(this.editor()).toBeVisible({ timeout: 20_000 })
  }

  editor(): Locator {
    return this.page.locator('.monaco-editor').first()
  }

  async selectResource(name: string): Promise<void> {
    const select = this.page.locator('.ant-select').first()
    if ((await select.textContent())?.trim() === name) return
    await select.click()
    await this.page.getByRole('option', { name, exact: true }).click()
  }

  /**
   * 用新内容替换编辑器的全部文本：全选后以粘贴事件一次性写入（与用户粘贴相同的路径）。
   * keyboard.insertText 在 Monaco 中按键入处理（逐字符自动缩进），几十 KB 的整份 DSL 需要数分钟。
   */
  async replaceSource(text: string): Promise<void> {
    await this.editor().locator('.view-lines').click()
    await this.page.keyboard.press('ControlOrMeta+A')
    await this.page.keyboard.press('Delete')
    // 粘贴事件发给编辑器当前的输入元素（textarea 或 EditContext 的 div）
    await this.page.evaluate((t) => {
      const data = new DataTransfer()
      data.setData('text/plain', t)
      document.activeElement?.dispatchEvent(
        new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
      )
    }, text)
  }

  /** 发布：保存草稿 → 迁移计划对话框 → 确认发布（Confirm = human 时再弹出确认对话框）。 */
  async publish(): Promise<Locator> {
    await this.page.locator('[data-action="publish"]').click()
    const plan = this.page.getByRole('dialog').filter({ hasText: '迁移计划' })
    await expect(plan).toBeVisible()
    return plan
  }

  async confirmPublish(plan: Locator): Promise<void> {
    await plan.getByRole('button', { name: '确认发布' }).click()
  }
}

/** /studio/:app/versions/:migration：迁移进度。 */
export class MigrationPage {
  constructor(readonly page: Page) {}

  card(): Locator {
    // 发布详情页（/studio/:app/versions/:id，ADR-043）
    return this.page.locator('[data-page="studio-version"]')
  }

  async expectCompleted(timeout = 90_000): Promise<void> {
    await expect(this.card().getByText('已完成').first()).toBeVisible({ timeout })
  }
}

/** /a/:app/approvals：审批中心。 */
export class ApprovalCenterPage {
  constructor(
    readonly page: Page,
    readonly app: string,
  ) {}

  async goto(): Promise<void> {
    await this.page.goto(`/a/${enc(this.app)}/approvals`)
  }

  /** 待办列表中的行：列表项只有审批标题、发起人、状态与时间（第 10.4.2 节 list_tasks 不含记录标题）。 */
  task(approvalTitle: string): Locator {
    return this.page.getByRole('tabpanel').locator('tbody tr').filter({ hasText: approvalTitle })
  }

  drawer(): Locator {
    return this.page.locator('.ant-drawer').filter({ hasText: '审批详情' })
  }

  /**
   * 打开待办并同意。recordTitle 给出时先确认详情中的关联记录摘要（approval.get 的 record）是这条记录，
   * 同一审批标题有多条待办时逐条打开查找。
   */
  async approve(approvalTitle: string, comment?: string, recordTitle?: string): Promise<void> {
    const d = this.drawer()
    const rows = this.task(approvalTitle)
    await expect(rows.first()).toBeVisible()
    if (recordTitle) {
      const n = await rows.count()
      for (let i = 0; i < n; i++) {
        await rows.nth(i).click()
        await expect(d.locator('[data-action="approve"]')).toBeVisible()
        if (await d.getByText(recordTitle, { exact: true }).count()) break
        if (i === n - 1) throw new Error(`待办中没有记录 ${recordTitle}`)
        await d.locator('.ant-drawer-close').click()
        await expect(d).toBeHidden()
      }
      await expect(d.getByText(recordTitle, { exact: true })).toBeVisible()
    } else {
      await rows.first().click()
    }
    await expect(d.locator('[data-action="approve"]')).toBeVisible()
    if (comment) await d.getByLabel('意见').fill(comment)
    await d.locator('[data-action="approve"]').click()
    await expect(this.page.getByText('已提交')).toBeVisible()
  }
}

/** 关联字段（记录选择器）：输入关键字后选择匹配的选项。 */
export async function selectRef(form: RecordFormPage, label: string, text: string): Promise<void> {
  const f = form.field(label)
  await f.click()
  await f.pressSequentially(text)
  // antd Select 的 role=option 是隐藏的无障碍列表（内容为值）；点击下拉层中可见的选项
  await form.page.locator('.ant-select-dropdown').getByText(text, { exact: true }).first().click()
}
