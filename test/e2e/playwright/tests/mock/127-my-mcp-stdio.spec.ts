// 在电脑环境里运行的自定义连接（第 23.5.8 节，ADR-413～416）：
// 员工：添加向导切到 "在我的电脑环境里运行" → 粘贴配置自动识别类型与环境变量 → 安装并连接 → 安装中 → 看到工具 → 完成；
// 卡片显示命令、运行情况（上次启动、回收）、重新安装、查看最近日志；安装失败给原因与日志；
// 网络地址的配置提示切回 "网络地址"；移动端（375 宽）与深色模式可用。
import type { Page } from '@playwright/test'
import { installPersonalMcp } from '../../mock/personalMcp.ts'
import { seedStdioMcp } from '../../mock/personalMcpStdio.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const SHOTS = process.env.ZEOKEEL_E2E_SHOTS_DIR

async function shot(page: Page, name: string, fullPage = false) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png`, fullPage })
}

const SNIPPET = JSON.stringify({
  mcpServers: {
    files: {
      command: 'npx',
      args: ['-y', '@modelcontextprotocol/server-filesystem', '/mnt/workspace'],
      env: { API_KEY: 'sk-123' },
    },
  },
})

test('添加在电脑环境里运行的连接：粘贴配置 → 识别 → 安装中 → 看到工具 → 卡片与日志 @mock', async ({
  page,
  backend,
  loginAs,
}) => {
  installPersonalMcp(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/me/connectors#custom')
  const root = page.locator('[data-zk="my-mcp"]')
  await expect(root).toContainText('还没有自定义连接', { timeout: 15_000 })
  await root.locator('[data-action="my-mcp-add"]').first().click()
  const drawer = page.getByRole('dialog', { name: '添加自定义连接' })
  await drawer.getByText('在我的电脑环境里运行').click()
  await expect(drawer).toContainText('适合说明里写着 npx、uvx、python -m 这类启动命令的服务')
  // 不填就安装：就地提示
  await drawer.locator('[data-action="my-mcp-stdio-install"]').click()
  await expect(drawer).toContainText('请填写启动命令，或粘贴配置')
  // 网络地址的配置：提示切回网络地址
  await drawer.locator('[data-field="command"]').fill('{"mcpServers":{"wiki":{"url":"http://wiki.intra/mcp"}}}')
  await expect(drawer.locator('[data-zk="my-mcp-stdio-detect"]')).toContainText('这是一个网络地址')
  // 粘贴整段配置：识别为 npm 包，环境变量自动填入（值隐藏）
  await drawer.locator('[data-field="command"]').fill(SNIPPET)
  const detect = drawer.locator('[data-zk="my-mcp-stdio-detect"]')
  await expect(detect).toContainText('识别为：npm 包 @modelcontextprotocol/server-filesystem')
  await expect(detect).toContainText('第一次会安装到你的工作区 .zeokeel/mcp/')
  await expect(drawer.locator('[data-field="env-name-0"]')).toHaveValue('API_KEY')
  await expect(drawer.locator('[data-field="env-value-0"]')).toHaveAttribute('type', 'password')
  await drawer.locator('[data-field="title"]').fill('文件助手')
  await shot(page, '01-stdio-form-desktop')
  await drawer.locator('[data-action="my-mcp-stdio-install"]').click()
  await expect(drawer.locator('[data-zk="my-mcp-stdio-installing"]')).toContainText('正在你的电脑环境里安装')
  await shot(page, '02-stdio-installing')
  const ready = drawer.locator('[data-zk="my-mcp-ready"]')
  await expect(ready).toContainText('已装好，读到 3 个工具', { timeout: 10_000 })
  await expect(ready).toContainText('读取文件')
  await shot(page, '03-stdio-ready')
  await drawer.locator('[data-action="my-mcp-finish"]').click()

  const card = root.locator('[data-zk="my-mcp-server"]')
  await expect(card).toHaveCount(1)
  await expect(card.locator('[data-zk="my-mcp-command"]')).toHaveText(
    'npx -y @modelcontextprotocol/server-filesystem /mnt/workspace',
  )
  await expect(card).toContainText('在你的电脑环境里运行')
  await expect(card.locator('[data-zk="my-mcp-run"]')).toContainText('运行中')
  await expect(card.locator('[data-zk="my-mcp-status"]')).toContainText('可用 · 3 个工具')
  // 员工侧不出现技术词
  await expect(card).not.toContainText('stdio')
  await expect(card).not.toContainText('沙箱')
  await shot(page, '04-stdio-card')

  // 查看最近日志：只有本人能看
  await card.locator('[data-action="row-more"]').click()
  await page.locator('[data-action="my-mcp-logs"]').click()
  const logs = page.locator('.ant-modal').filter({ hasText: '的最近日志' })
  await expect(logs).toContainText('日志只有你自己能看到')
  await expect(logs.locator('[data-zk="my-mcp-log-text"]')).toContainText(
    'Secure MCP Filesystem Server running on stdio',
  )
  await logs.getByRole('tab', { name: '安装日志' }).click()
  await expect(logs).toContainText('added 12 packages')
  await shot(page, '05-stdio-logs')
  await logs.locator('.ant-modal-close').click()

  // 修改：命令与变量名带出，值不回显
  await card.locator('[data-action="my-mcp-edit"]').click()
  const edit = page.locator('[data-zk="my-mcp-stdio-edit"]')
  await expect(edit.locator('[data-field="command"]')).toHaveValue(
    'npx -y @modelcontextprotocol/server-filesystem /mnt/workspace',
  )
  await expect(edit.locator('[data-field="env-name-0"]')).toHaveValue('API_KEY')
  await expect(edit.locator('[data-field="env-value-0"]')).toHaveValue('')
  await expect(edit.locator('[data-field="env-value-0"]')).toHaveAttribute('placeholder', '已保存，留空不修改')
  await edit.locator('[data-action="my-mcp-save"]').click()
  await expect(page.locator('.ant-message')).toContainText('已保存')
})

test('安装失败：给出原因，可查看安装日志 @mock', async ({ page, backend, loginAs }) => {
  installPersonalMcp(backend)
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAs('sales1')
  await page.goto('/me/connectors#custom')
  const root = page.locator('[data-zk="my-mcp"]')
  await expect(root).toContainText('还没有自定义连接', { timeout: 15_000 })
  await root.locator('[data-action="my-mcp-add"]').first().click()
  const drawer = page.getByRole('dialog', { name: '添加自定义连接' })
  await drawer.getByText('在我的电脑环境里运行').click()
  await drawer.locator('[data-field="command"]').fill('npx -y @acme/notfound-server')
  await expect(drawer.locator('[data-zk="my-mcp-stdio-detect"]')).toContainText('npm 包 @acme/notfound-server')
  await drawer.locator('[data-action="my-mcp-stdio-install"]').click()
  const failed = drawer.locator('[data-zk="my-mcp-stdio-failed"]')
  await expect(failed).toContainText('找不到这个包', { timeout: 10_000 })
  await failed.locator('[data-action="my-mcp-logs"]').click()
  const logs = page.locator('.ant-modal').filter({ hasText: '的最近日志' })
  await expect(logs.locator('[data-zk="my-mcp-log-text"]')).toContainText('404 Not Found')
  await shot(page, '06-stdio-failed-log')
  await logs.locator('.ant-modal-close').click()
  await drawer.locator('[data-action="my-mcp-finish"], button:has-text("关闭")').first().click()
  const card = root.locator('[data-zk="my-mcp-server"]')
  await expect(card.locator('[data-zk="my-mcp-status"]')).toContainText('安装失败')
  await expect(card.locator('[data-zk="my-mcp-error"]')).toContainText('找不到这个包')
  await shot(page, '07-stdio-failed-card')
})

test('移动端 375 宽与深色模式：卡片看状态、添加向导可用 @mock', async ({ page, backend, crm, loginAs }) => {
  const m = installPersonalMcp(backend)
  seedStdioMcp(m, crm.users.sales1.id)
  backend.on('platform.ui.preferences.get', () => ({ preferences: { theme: 'dark' } }))
  await page.setViewportSize({ width: 375, height: 812 })
  await loginAs('sales1')
  await page.goto('/me/connectors#custom')
  const card = page.locator('[data-zk="my-mcp-server"]')
  await expect(card.locator('[data-zk="my-mcp-status"]')).toContainText('可用 · 3 个工具', { timeout: 15_000 })
  await expect(card.locator('[data-zk="my-mcp-run"]')).toContainText('未运行')
  await expect(card.locator('[data-zk="my-mcp-run"]')).toContainText('电脑环境空闲回收时关闭')
  // 卡片不横向溢出
  const box = await card.boundingBox()
  expect((box?.x ?? 0) + (box?.width ?? 0)).toBeLessThanOrEqual(376)
  await card.scrollIntoViewIfNeeded()
  await shot(page, '08-mobile-dark-card', true)
  await page.locator('[data-action="my-mcp-add"]').first().click()
  const drawer = page.getByRole('dialog', { name: '添加自定义连接' })
  await drawer.getByText('在我的电脑环境里运行').click()
  await drawer.locator('[data-field="command"]').fill('uvx mcp-server-time')
  await expect(drawer.locator('[data-zk="my-mcp-stdio-detect"]')).toContainText('Python 工具 mcp-server-time')
  const dbox = await drawer.boundingBox()
  expect(dbox?.width ?? 0).toBeGreaterThan(360)
  await shot(page, '09-mobile-dark-add')
  await drawer.locator('[data-action="my-mcp-stdio-install"]').click()
  await expect(drawer.locator('[data-zk="my-mcp-ready"]')).toContainText('已装好', { timeout: 10_000 })
  await shot(page, '10-mobile-dark-ready')
})
