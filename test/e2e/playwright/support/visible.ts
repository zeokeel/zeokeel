// 布局断言：元素完全落在视口（及可选的容器）之内。抽屉、弹层有进场动画，先等动画结束再判断与截图，
// 否则会把滑入中的半透明画面当成布局问题（曾经的 "问助理" 截图即如此）。
import type { Locator, Page } from '@playwright/test'
import { expect } from '@playwright/test'

/** 等页面上的 CSS 过渡与动画都结束。 */
export async function animationsSettled(page: Page): Promise<void> {
  await page.waitForFunction(() =>
    document.getAnimations().every((a) => a.playState !== 'running' || a.effect?.getTiming().iterations === Infinity),
  )
}

/** 断言 target 在水平与垂直方向都完全可见：不超出视口，也不超出 container（如抽屉面板）。 */
export async function expectFullyVisible(page: Page, target: Locator, container?: Locator): Promise<void> {
  await animationsSettled(page)
  await expect
    .poll(async () => {
      const vp = page.viewportSize()
      const b = await target.boundingBox()
      if (!vp || !b) return '不可见'
      const out = (r: { x: number; y: number; width: number; height: number }, what: string) =>
        b.x < r.x - 0.5 ||
        b.y < r.y - 0.5 ||
        b.x + b.width > r.x + r.width + 0.5 ||
        b.y + b.height > r.y + r.height + 0.5
          ? `超出${what}：元素 [${b.x}, ${b.y}, ${b.width}×${b.height}]，${what} [${r.x}, ${r.y}, ${r.width}×${r.height}]`
          : undefined
      const c = container ? await container.boundingBox() : null
      return out({ x: 0, y: 0, ...vp }, '视口') ?? (c ? out(c, '容器') : undefined) ?? 'ok'
    })
    .toBe('ok')
}
