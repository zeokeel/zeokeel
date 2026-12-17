// 视觉回归（第 20.7.4 节、ADR-262、ADR-450）：关键页面 × 1440 / 375 × 浅色 / 暗色，Playwright 内置 toHaveScreenshot（不新增依赖）。
// 稳定性：mock 数据、固定时钟（2026-12-15 10:00 Asia/Shanghai）、等待字体与网络空闲、禁用动画与光标、相对时间打码。
// 基线不进 git：默认在 test/e2e/playwright/.visual-snapshots/（已忽略），也可用 ZEOKEEL_VISUAL_SNAPSHOT_DIR 指向外部目录；
// 无基线时用例显式 skip（仓库只存代码）。生成/更新基线：
//   ZEOKEEL_VISUAL_UPDATE=1 pnpm exec playwright test --project=mock --grep @visual --update-snapshots
import { existsSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import type { BrowserContext, Page } from '@playwright/test'
import { installAdminAssistant } from '../../mock/adminAssistant.ts'
import { installAssistant } from '../../mock/assistant.ts'
import type { MockBackend } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { PermScenario } from '../../mock/perm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'
import { animationsSettled } from '../../support/visible.ts'

const FIXED = new Date('2026-12-15T10:00:00+08:00')
const THEMES = ['light', 'dark'] as const
const DESKTOP_WIDTHS = [1440, 375] as const
type Theme = (typeof THEMES)[number]

const visualSnapshotDir =
  process.env.ZEOKEEL_VISUAL_SNAPSHOT_DIR ?? fileURLToPath(new URL('../../.visual-snapshots/', import.meta.url))
const hasVisualBaseline =
  process.env.ZEOKEEL_VISUAL_UPDATE === '1' ||
  (existsSync(visualSnapshotDir) && readdirSync(visualSnapshotDir).some((f) => f.endsWith('.png')))
const skipReason =
  '视觉基线不在仓库中：设置 ZEOKEEL_VISUAL_SNAPSHOT_DIR 指向基线目录，或 ZEOKEEL_VISUAL_UPDATE=1 生成基线'
test.skip(() => !hasVisualBaseline, skipReason)

async function setup(page: Page, backend: MockBackend, theme: Theme, width: number) {
  backend.on('platform.ui.preferences.get', () => ({ preferences: { 'assistant.onboarding': 'done', theme } }))
  await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' })
  await page.clock.setFixedTime(FIXED)
  await page.setViewportSize({ width, height: width >= 1024 ? 900 : 812 })
}

/** 截图前：字体就绪、网络空闲、动画结束；相对时间与诊断编号打码。 */
async function snap(page: Page, name: string) {
  await page.evaluate(() => document.fonts.ready.then(() => undefined))
  await page.waitForLoadState('networkidle')
  await animationsSettled(page)
  await expect(page).toHaveScreenshot(name, {
    animations: 'disabled',
    caret: 'hide',
    maxDiffPixelRatio: 0.01,
    threshold: 0.2,
    // 确认卡的剩余时间取决于 mock 后端的真实时钟，打码
    mask: [page.locator('time'), page.locator('[data-zk="crash-ref"]'), page.locator('div[data-status]')],
  })
}

interface PageCase {
  name: string
  user: 'sales1' | 'admin'
  /** 准备数据并打开页面，返回后截图。 */
  open: (a: { page: Page; backend: MockBackend; context: BrowserContext; crm: CrmScenario }) => Promise<void>
}

const DESKTOP: PageCase[] = [
  {
    name: 'ai-home',
    user: 'sales1',
    open: async ({ page, backend, context }) => {
      await installAssistant(backend, context)
      await page.goto('/assistant')
      await expect(page.locator('[data-zk="ai-greeting"]')).toBeVisible()
      await expect(page.locator('[data-zk="home-todo"]:not([data-state="loading"])')).toBeVisible()
    },
  },
  {
    name: 'ai-chat-confirm',
    user: 'sales1',
    open: async ({ page, backend, context }) => {
      await installAssistant(backend, context)
      await page.goto('/assistant')
      await page.locator('[data-zk="assistant-input"]').fill('帮我新建客户 华东精密')
      await page.locator('[data-action="assistant-send"]').click()
      await expect(page.getByRole('button', { name: '允许执行' })).toBeVisible()
      await expect(page.locator('[data-section="params"]')).toContainText('华东精密')
    },
  },
  {
    name: 'ai-files',
    user: 'sales1',
    open: async ({ page, backend, context }) => {
      await installAssistant(backend, context)
      await page.goto('/assistant/files')
      await expect(page.locator('[data-zk="app-main"]')).toBeVisible()
      await expect(page.locator('.ant-skeleton')).toHaveCount(0)
    },
  },
  {
    name: 'apps',
    user: 'sales1',
    open: async ({ page }) => {
      await page.goto('/apps')
      await expect(page.getByText('客户关系管理').first()).toBeVisible()
    },
  },
  {
    name: 'app-record-detail',
    user: 'sales1',
    open: async ({ page, crm }) => {
      const id = [...crm.table('customer').values()][0]?.id as string
      await page.goto(`/a/crm/objects/customer/${id}`)
      await expect(page.locator('.ant-skeleton')).toHaveCount(0)
      await expect(page.locator('main')).toBeVisible()
    },
  },
  {
    name: 'admin-assistant',
    user: 'admin',
    open: async ({ page, backend }) => {
      installAdminAssistant(backend)
      await page.goto('/admin/assistant')
      await expect(page.locator('.ant-skeleton')).toHaveCount(0)
    },
  },
  {
    name: 'admin-overview',
    user: 'admin',
    open: async ({ page, backend }) => {
      installAdminAssistant(backend)
      await page.goto('/admin')
      await expect(page.locator('.ant-skeleton')).toHaveCount(0)
    },
  },
  {
    name: 'admin-billing',
    user: 'admin',
    open: async ({ page, backend }) => {
      installAdminAssistant(backend)
      // 计费并入 "模型与计费" 的页签（ADR-421）
      await page.goto('/admin/models/billing')
      await expect(page.locator('.ant-skeleton')).toHaveCount(0)
    },
  },
  {
    name: 'studio-roles-members',
    user: 'admin',
    open: async ({ page, backend, crm }) => {
      // 角色、默认业务角色与成员（与 84-perm-roles-members 同一场景）
      new PermScenario(backend, crm)
      await page.goto('/studio/crm/roles')
      // 窄屏（< 768）构建工作室整页降级为 "请在电脑上使用"（第八轮审计）
      if ((page.viewportSize()?.width ?? 1440) >= 768) {
        await expect(page.locator('[data-role="sales"]').getByRole('radio')).toBeChecked()
        await expect(page.locator('.ant-skeleton')).toHaveCount(0)
      } else {
        await expect(page.locator('[data-zk="studio-desktop-only"]')).toBeVisible()
      }
    },
  },
]

const MOBILE: PageCase[] = [
  {
    name: 'm-assistant',
    user: 'sales1',
    open: async ({ page, backend, context }) => {
      await installAssistant(backend, context)
      await page.goto('/m/assistant')
      await expect(page.locator('[data-zk="m-assistant"]')).toBeVisible()
    },
  },
  {
    name: 'm-todo',
    user: 'sales1',
    open: async ({ page }) => {
      await page.goto('/m/todo')
      await expect(page.locator('.adm-skeleton')).toHaveCount(0)
    },
  },
]

for (const theme of THEMES) {
  for (const width of DESKTOP_WIDTHS) {
    for (const c of DESKTOP) {
      test(`视觉：${c.name} ${width} ${theme} @mock @visual`, async ({ page, backend, context, crm, loginAs }) => {
        await setup(page, backend, theme, width)
        await loginAs(c.user)
        await c.open({ page, backend, context, crm })
        await snap(page, `${c.name}-${width}-${theme}.png`)
      })
    }
  }
  for (const c of MOBILE) {
      test(`视觉：${c.name} 375 ${theme} @mock @visual`, async ({ page, backend, context, crm, loginAs }) => {
        await setup(page, backend, theme, 375)
      await loginAs(c.user)
      await c.open({ page, backend, context, crm })
      await snap(page, `${c.name}-375-${theme}.png`)
    })
  }
}
