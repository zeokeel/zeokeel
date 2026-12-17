// 无障碍与窄屏（第 12.10.6 节、第 12.12.2 节、ADR-042）：
//   - 每个页面恰好一个 main 地标；
//   - 登录页键盘顺序：用户名（自动聚焦）→ 密码 → 登录；
//   - 键盘焦点环与背景对比度 ≥ 3:1（按实际计算样式算）；
//   - 428 确认对话框：role="dialog"、aria-modal、aria-labelledby，Tab 不会离开对话框，Esc 关闭，焦点回到触发元素附近；
//   - 375px 宽的应用页面：不显示 64px 窄侧栏（竖排单字），导航收进抽屉，手机版建议是醒目的按钮；
//   - 点击目标至少 32×32，触屏（粗指针）上图标按钮与芯片至少 44×44。
import type { Page } from '@playwright/test'
import { OPPORTUNITY_YAML } from '../../mock/crm.ts'
import { confirmDialog, DslEditorPage } from '../../pages/index.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

/** 页面上下文中执行：WCAG 对比度（颜色取计算样式 rgb()/rgba()，透明色按白底混合）。 */
const CONTRAST_FN = `
window.__zkContrast = (a, b) => {
  const parse = (s) => {
    const m = s.match(/rgba?\\(([^)]+)\\)/)
    if (!m) return [255, 255, 255]
    const p = m[1].split(/[ ,/]+/).filter(Boolean).map(Number)
    const alpha = p.length > 3 ? p[3] : 1
    return p.slice(0, 3).map((v) => v * alpha + 255 * (1 - alpha))
  }
  const lum = (c) => {
    const [r, g, bl] = parse(c).map((v) => {
      v /= 255
      return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4
    })
    return 0.2126 * r + 0.7152 * g + 0.0722 * bl
  }
  const x = lum(a), y = lum(b)
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05)
}
window.__zkBg = (el) => {
  for (let e = el; e; e = e.parentElement) {
    const bg = getComputedStyle(e).backgroundColor
    if (bg && !/rgba\\([^)]*,\\s*0\\)$/.test(bg) && bg !== 'transparent') return bg
  }
  return 'rgb(255, 255, 255)'
}
`

/** 当前聚焦元素的焦点指示：outline（有宽度时）与其外侧背景的对比度。 */
async function focusRing(page: Page): Promise<{ what: string; width: number; ratio: number }> {
  return page.evaluate(() => {
    const w = window as unknown as {
      __zkContrast: (a: string, b: string) => number
      __zkBg: (e: Element | null) => string
    }
    const el = document.activeElement as HTMLElement
    // antd 复选框 / 单选框的 outline 画在可见的外层上
    const ringEl = (el.closest('.ant-checkbox-wrapper,.ant-radio-wrapper') as HTMLElement | null) ?? el
    const st = getComputedStyle(ringEl)
    const width = st.outlineStyle === 'none' ? 0 : Number.parseFloat(st.outlineWidth)
    const outside = w.__zkBg(ringEl.parentElement)
    return {
      what: `${el.tagName}.${String(el.className).slice(0, 40)} ${(el.textContent ?? '').trim().slice(0, 12)}`,
      width,
      ratio: width > 0 ? w.__zkContrast(st.outlineColor, outside) : 0,
    }
  })
}

const INTERACTIVE =
  'a[href],button,[role="button"],[role="menuitem"],[role="tab"],[role="checkbox"],[role="switch"],input:not([type="hidden"]),select,textarea'
/** 实际的点击区域：antd 菜单项、输入框外层等容器整体可点，按容器计算。 */
const HIT_CONTAINER = '.ant-menu-item,.ant-menu-submenu-title,.ant-input-affix-wrapper,.ant-select,.ant-picker'

async function smallTargets(page: Page, min: number, selector = INTERACTIVE): Promise<string[]> {
  return page.evaluate(
    ([sel, hit, m]) => {
      const out: string[] = []
      for (const el of document.querySelectorAll<HTMLElement>(sel as string)) {
        const box = (el.closest(hit as string) as HTMLElement | null) ?? el
        const r = box.getBoundingClientRect()
        if (r.width === 0 || r.height === 0 || getComputedStyle(el).visibility === 'hidden') continue
        // 句中的行内链接不受尺寸要求约束（WCAG 2.5.8 的 inline 例外）
        if (el.tagName === 'A' && getComputedStyle(el).display === 'inline') continue
        if (r.width < (m as number) || r.height < (m as number)) {
          const name = (el.getAttribute('aria-label') ?? el.textContent ?? '').trim().slice(0, 16)
          out.push(
            `${el.tagName}.${String(el.className).slice(0, 40)} "${name}" ${Math.round(r.width)}×${Math.round(r.height)}`,
          )
        }
      }
      return out
    },
    [selector, HIT_CONTAINER, min] as const,
  )
}

test.describe('无障碍：地标、键盘、焦点环 @mock', () => {
  for (const path of ['/', '/new', '/a/crm', '/studio/crm']) {
    test(`${path}：恰好一个 main 地标，"跳到主要内容" 把焦点移到 main @mock`, async ({ page, loginAs }) => {
      await loginAs('admin')
      await page.goto(path)
      await page.waitForLoadState('networkidle')
      await expect(page.locator('main')).toHaveCount(1)
      await expect(page.getByRole('main')).toHaveCount(1)
      await page.keyboard.press('Tab')
      const skip = page.getByRole('link', { name: '跳到主要内容' })
      await expect(skip).toBeFocused()
      await expect(skip).toBeInViewport()
      await page.keyboard.press('Enter')
      await expect(page.locator('main#main')).toBeFocused()
    })
  }

  test('移动端页面也有且只有一个 main @mock', async ({ page, loginAs }) => {
    await loginAs('admin')
    await page.setViewportSize({ width: 375, height: 800 })
    await page.goto('/m/a/crm')
    await page.waitForLoadState('networkidle')
    await expect(page.locator('main')).toHaveCount(1)
  })

  test('登录页：用户名自动聚焦，Tab 顺序 用户名 → 密码 → 登录 @mock', async ({ page, crm: _crm }) => {
    await page.goto('/login')
    const user = page.getByLabel('用户名')
    const pass = page.getByLabel('密码', { exact: true })
    const submit = page.getByRole('button', { name: '登 录' }).or(page.getByRole('button', { name: '登录' }))
    await expect(user).toBeFocused()
    await page.keyboard.press('Tab')
    await expect(pass).toBeFocused()
    // 密码框之后是 "显示密码" 切换（可选），然后是登录按钮
    await page.keyboard.press('Tab')
    if (!(await submit.evaluate((e) => e === document.activeElement))) {
      await expect(page.locator('.ant-input-password-icon')).toBeFocused()
      await page.keyboard.press('Tab')
    }
    await expect(submit).toBeFocused()
    // 文档顺序中第一个可聚焦元素就是用户名（品牌区没有抢在前面的可聚焦元素，也没有正数 tabindex）
    const first = await page.evaluate(() => {
      const sel = 'a[href],button,input:not([type="hidden"]),select,textarea,[tabindex]'
      const els = [...document.querySelectorAll<HTMLElement>(sel)].filter((e) => e.tabIndex >= 0)
      return { id: els[0]?.id, positive: els.filter((e) => e.tabIndex > 0).length }
    })
    expect(first).toEqual({ id: 'username', positive: 0 })
  })

  test('键盘焦点环与背景对比度 ≥ 3:1（按钮、输入框、芯片、链接、菜单）@mock', async ({ page, loginAs }) => {
    await page.addInitScript(CONTRAST_FN)
    await loginAs('admin')
    await page.goto('/new')
    await page.waitForLoadState('networkidle')
    const seen: string[] = []
    const bad: string[] = []
    for (let i = 0; i < 30; i++) {
      await page.keyboard.press('Tab')
      const r = await focusRing(page)
      seen.push(r.what)
      // 输入框以边框 + 外描边表示焦点（outline 为 none），单独检查
      if (r.width === 0) continue
      if (r.ratio < 3) bad.push(`${r.what}：${r.ratio.toFixed(2)}:1`)
    }
    expect(bad, `焦点环对比度不足：\n${bad.join('\n')}\n（经过：${seen.join(' | ')}）`).toEqual([])
    // 至少检查到了按钮与链接
    expect(seen.some((s) => s.startsWith('BUTTON'))).toBe(true)
    expect(seen.some((s) => s.startsWith('A'))).toBe(true)

    // 输入框：聚焦时边框为焦点色，且与背景 ≥ 3:1
    const input = page.locator('.ant-input-affix-wrapper').first()
    await input.locator('input').focus()
    // antd 的边框颜色有过渡动画（约 0.2s）：聚焦后立即读取会得到中间色，等过渡结束后再比较
    await expect
      .poll(() =>
        input.evaluate((el) => {
          const w = window as unknown as {
            __zkContrast: (a: string, b: string) => number
            __zkBg: (e: Element | null) => string
          }
          return w.__zkContrast(getComputedStyle(el).borderTopColor, w.__zkBg(el.parentElement))
        }),
      )
      .toBeGreaterThanOrEqual(3)
  })

  test('禁用按钮文字与禁用底色对比度 ≥ 3:1 @mock', async ({ page, loginAs }) => {
    await page.addInitScript(CONTRAST_FN)
    await loginAs('admin')
    await page.goto('/studio/crm')
    const btn = page.locator('button[disabled].ant-btn-primary, button[disabled].ant-btn').first()
    await page.waitForLoadState('networkidle')
    test.skip((await btn.count()) === 0, '页面上没有禁用按钮')
    const ratio = await btn.evaluate((el) => {
      const w = window as unknown as {
        __zkContrast: (a: string, b: string) => number
        __zkBg: (e: Element | null) => string
      }
      return w.__zkContrast(getComputedStyle(el).color, w.__zkBg(el))
    })
    expect(ratio).toBeGreaterThanOrEqual(3)
  })
})

test('428 确认对话框：dialog 语义、Tab 留在对话框内、Esc 关闭后焦点回到页面 @mock', async ({
  page,
  crm: _crm,
  loginAs,
}) => {
  // DSL 编辑器（Monaco）在整套并行运行时加载较慢
  test.setTimeout(120_000)
  await loginAs('admin')
  const dsl = new DslEditorPage(page, 'crm')
  await dsl.goto()
  await dsl.replaceSource(OPPORTUNITY_YAML.replace('      competitors:\n', '      rivals:\n'))
  const plan = await dsl.publish()
  await dsl.confirmPublish(plan)
  const dialog = confirmDialog(page).root
  await expect(dialog).toBeVisible()
  await expect(dialog).toHaveAttribute('aria-modal', 'true')
  const labelledby = await dialog.getAttribute('aria-labelledby')
  expect(labelledby).toBeTruthy()
  await expect(page.locator(`[id="${labelledby}"]`)).toHaveText('确认操作')
  await expect(dialog.locator('[data-action="approve"]')).toBeVisible()

  // 初始焦点在对话框内
  await expect.poll(() => dialog.evaluate((d) => d.contains(document.activeElement))).toBe(true)
  // Tab / Shift+Tab 各 15 次，焦点始终在对话框内
  for (const key of ['Tab', 'Shift+Tab']) {
    for (let i = 0; i < 15; i++) {
      await page.keyboard.press(key)
      const inside = await dialog.evaluate((d) => d.contains(document.activeElement))
      expect(inside, `${key} 第 ${i + 1} 次后焦点离开了对话框`).toBe(true)
    }
  }
  // Esc 关闭；焦点不落在 <body>
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await expect.poll(() => page.evaluate(() => document.activeElement?.tagName)).not.toBe('BODY')
})

test.describe('375px 应用页面 @mock', () => {
  test.use({ viewport: { width: 375, height: 800 } })

  test('不显示 64px 窄侧栏；导航收进抽屉（完整菜单文字）；手机版建议是醒目的按钮 @mock', async ({ page, loginAs }) => {
    await loginAs('admin')
    await page.goto('/a/crm')
    await page.waitForLoadState('networkidle')
    await expect(page.locator('.ant-layout-sider')).toHaveCount(0)
    await expect(page.locator('.ant-menu-inline-collapsed')).toHaveCount(0)

    // 手机版建议：主按钮、链接到同一页面的手机版、足够大
    const cta = page.locator('[data-action="open-mobile"]')
    await expect(cta).toBeVisible()
    await expect(cta).toHaveAttribute('href', /^\/m\/a\/crm/)
    const box = await cta.boundingBox()
    expect(box && box.height >= 40 && box.width >= 300).toBe(true)

    // 菜单按钮打开抽屉（统一外壳，ADR-424），菜单项是完整文字；抽屉里还有搜索、头像与通知
    const toggle = page.locator('[data-action="sider-drawer"]')
    await expect(toggle).toBeVisible()
    await toggle.click()
    const drawer = page.locator('.zk-shell-drawer')
    await expect(drawer.locator('[data-zk="sidebar-dock"] [data-action="user-menu"]')).toBeVisible()
    await expect(drawer.locator('[data-zk="sidebar-search"]')).toBeVisible()
    await expect(drawer.locator('.ant-menu').first()).toBeVisible()
    await expect(toggle).toHaveAttribute('aria-expanded', 'true')
    await expect(page.locator(`#${await toggle.getAttribute('aria-controls')}`)).toHaveCount(1)
    const menu = drawer.locator('[data-zk="site-sider"]')
    const labels = await menu.locator('.ant-menu-item').allInnerTexts()
    expect(labels.length).toBeGreaterThan(0)
    expect(labels.some((l) => l.trim().length > 1)).toBe(true)
    const itemWidth = (await menu.locator('.ant-menu-item').first().boundingBox())?.width ?? 0
    expect(itemWidth).toBeGreaterThan(200)
    // 选择菜单项后抽屉关闭
    await menu.locator('.ant-menu-item').last().click()
    await expect(menu).toBeHidden()

    // "继续使用电脑版" 关闭建议
    await page.locator('[data-action="dismiss-mobile"]').click()
    await expect(cta).toHaveCount(0)
    // 页面不出现水平滚动
    const sw = await page.evaluate(() => document.documentElement.scrollWidth)
    expect(sw).toBeLessThanOrEqual(375)
  })
})

test.describe('点击目标尺寸 @mock', () => {
  for (const path of ['/', '/new', '/a/crm']) {
    test(`${path}：交互元素至少 32×32 @mock`, async ({ page, loginAs }) => {
      await loginAs('admin')
      await page.setViewportSize({ width: 1280, height: 900 })
      await page.goto(path)
      await page.waitForLoadState('networkidle')
      expect(await smallTargets(page, 32)).toEqual([])
    })
  }

  test.describe('触屏（粗指针） @mock', () => {
    test.use({ viewport: { width: 375, height: 800 }, hasTouch: true, isMobile: true })
    test('应用页面：图标按钮、菜单按钮、芯片与文字链接至少 44×44 @mock', async ({ page, loginAs }) => {
      await loginAs('admin')
      await page.goto('/a/crm')
      await page.waitForLoadState('networkidle')
      expect(await page.evaluate(() => matchMedia('(pointer: coarse)').matches)).toBe(true)
      const sel = '.ant-btn-icon-only,.zk-chip,.zk-text-link,[data-action="sider-drawer"],[data-action="open-mobile"]'
      expect(await page.locator(sel).count()).toBeGreaterThan(0)
      expect(await smallTargets(page, 44, sel)).toEqual([])
    })
  })
})

test('构建工作室：助手入口在操作栏；宽屏打开后停靠、不遮挡 "发布"；空对话有示例提问 @mock', async ({
  page,
  backend,
  crm: _crm,
  loginAs,
}) => {
  backend.on('crm.assistant.chat', () => ({}))
  backend.on('crm.assistant.status', () => ({ configured: true }))
  backend.on('crm.assistant.conversation.list', () => ({ items: [] }))
  await loginAs('admin')
  // 1280：并排放不下，面板为带遮罩的模态抽屉（不是盖在页面按钮上却不挡操作的无遮罩抽屉）
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.goto('/studio/crm')
  await page.waitForLoadState('networkidle')
  await expect(page.locator('.ant-float-btn')).toHaveCount(0)
  const open = page.locator('[data-action="open-assistant"]')
  await expect(open).toHaveAccessibleName(/AI 助手/)
  await open.click()
  await expect(page.locator('.zk-assistant-drawer .ant-drawer-mask')).toBeVisible()
  await expect(page.locator('html')).not.toHaveAttribute('data-zk-assistant', 'docked')
  await page.keyboard.press('Escape')
  await expect(page.locator('.zk-assistant-drawer .ant-drawer-mask')).toBeHidden()

  // 1440：非模态停靠，内容区让位
  await page.setViewportSize({ width: 1440, height: 900 })
  await open.click()
  await expect(page.locator('html')).toHaveAttribute('data-zk-assistant', 'docked')
  await expect(page.locator('.zk-assistant-drawer .ant-drawer-mask')).toHaveCount(0)
  const examples = page.locator('[data-zk="assistant-examples"] .zk-chip')
  await expect(examples).toHaveCount(4)

  // 操作栏右侧的按钮（"发布"）仍可点击：其中心点的最上层元素是它自己
  const publish = page.locator('[data-action="go-publish"]')
  await expect(publish).toBeVisible()
  // 等待内容区让位动画结束
  await page.waitForTimeout(400)
  const hit = await publish.evaluate((el) => {
    const r = el.getBoundingClientRect()
    const top = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)
    return !!top && (el === top || el.contains(top))
  })
  expect(hit).toBe(true)

  // 点击示例：填入输入框并聚焦（不直接发送）
  const text = (await examples.first().innerText()).trim()
  await examples.first().click()
  const input = page.locator('.zk-assistant-drawer textarea')
  await expect(input).toHaveValue(text)
  await expect(input).toBeFocused()
  expect(backend.callsOf('crm.assistant.chat')).toHaveLength(0)

  // 关闭后内容区恢复
  await page.locator('.zk-assistant-drawer .ant-drawer-close').click()
  await expect(page.locator('html')).not.toHaveAttribute('data-zk-assistant', 'docked')
})
