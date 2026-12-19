// 表格 / 列表行内操作（RowActions，ADR-135）：1–2 个高频操作外露，其余（含危险操作）收在 "更多操作" 菜单中。
import type { Locator, Page } from '@playwright/test'

/** 打开某一行的 "更多操作" 菜单，返回名称以 name 开头的菜单项（禁用项的名称后附原因）。 */
export async function rowMenuItem(page: Page, row: Locator, name: string): Promise<Locator> {
  await row.locator('[data-action="row-more"]').click()
  return page
    .locator('.ant-dropdown:not(.ant-dropdown-hidden)')
    .last()
    .getByRole('menuitem', { name: new RegExp(`^${name}`) })
}

/** 点击行内 "更多操作" 菜单中的一项；confirm 为 true 时再点确认对话框的确认按钮（与操作同名，ADR-472；旧页面为 "确定"）。 */
export async function rowMenuAction(page: Page, row: Locator, name: string, confirm = false): Promise<void> {
  await (await rowMenuItem(page, row, name)).click()
  if (confirm)
    await page
      .locator('.ant-modal-confirm')
      .getByRole('button', { name: new RegExp(`^(${[...name].join('\\s*')}|确\\s*定|OK)$`) })
      .click()
}
