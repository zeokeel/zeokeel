import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { darkTokens, tokens } from '@zeokeel/ui'
import { describe, expect, it } from 'vitest'
import {
  brandIndexHtml,
  brandManifest,
  defaultBrandAssetsDir,
  loadBrand,
  manifestColors,
} from '../../../scripts/build/brand.ts'

// 可安装应用（第 12.14 节，ADR-433）：桌面端 manifest 作用域为整站 "/"，移动端为 "/m/"（手机打开 "/" 时入口先跳到 /m，
// 所以手机上安装的是移动端）。名称、标语、图标与入口页标题来自品牌源 brands/<brand>/（brands/README.md、ADR-449），
// 由 Vite 品牌插件生成 manifest / 替换 %BRAND_NAME%，不再在 app public 下保留副本。
const APPS = fileURLToPath(new URL('../../', import.meta.url))
const read = (p: string) => readFileSync(`${APPS}${p}`, 'utf8')
const brand = loadBrand()

interface Manifest {
  id: string
  name: string
  short_name: string
  description: string
  start_url: string
  scope: string
  display: string
  theme_color: string
  background_color: string
  icons: Array<{ src: string; sizes: string; type: string; purpose?: string }>
  user_preferences?: { color_scheme?: { dark?: { theme_color?: string; background_color?: string } } }
}

const ends = [
  { app: 'console', scope: '/', base: '/', index: 'console/index.html' },
  { app: 'mobile', scope: '/m/', base: '/m/', index: 'mobile/index.html' },
] as const

describe.each(ends)('$app 的 manifest（由品牌源与品牌插件生成）', ({ app, scope, base, index }) => {
  const m = brandManifest(brand, app) as unknown as Manifest

  it('品牌名称、独立窗口、作用域与起始地址', () => {
    expect(m.name).toBe(brand.name)
    expect(m.short_name).toBe(brand.shortName)
    expect(m.short_name.length).toBeLessThanOrEqual(12)
    expect(m.description).toBe(brand.tagline)
    expect(m.display).toBe('standalone')
    expect(m.scope).toBe(scope)
    expect(m.id).toBe(scope)
    expect(m.start_url.startsWith(scope)).toBe(true)
  })

  it('颜色取设计 token：标题栏 = 容器底色，启动页 = 页面底色；深色另给一套', () => {
    expect(m.theme_color).toBe(tokens.color.bgContainer)
    expect(m.background_color).toBe(tokens.color.bgLayout)
    expect(manifestColors.theme).toBe(tokens.color.bgContainer)
    expect(manifestColors.background).toBe(tokens.color.bgLayout)
    expect(m.user_preferences?.color_scheme?.dark).toEqual({
      theme_color: darkTokens.color.bgContainer,
      background_color: darkTokens.color.bgLayout,
    })
  })

  it('图标：SVG、192、512 与可遮罩 512，构建期派生的文件都存在', () => {
    const want = [
      'any image/svg+xml any',
      '192x192 image/png any',
      '512x512 image/png any',
      '512x512 image/png maskable',
    ]
    expect(m.icons.map((i) => `${i.sizes} ${i.type} ${i.purpose}`)).toEqual(want)
    for (const i of m.icons) {
      expect(existsSync(join(defaultBrandAssetsDir, 'icons', i.src.replace(/^\/icons\//, ''))), i.src).toBe(true)
    }
  })

  it('入口页：manifest、浅/深色 favicon、按系统明暗的 theme-color、apple-touch-icon 与 iOS 独立窗口 meta，没有内联脚本', () => {
    const source = read(index)
    expect(source).toContain('<title>%BRAND_NAME%</title>')
    const html = brandIndexHtml(source, brand, base)
    expect(html).toContain(`<link rel="manifest" href="${base}manifest.webmanifest" />`)
    expect(html).toContain(`<link rel="icon" type="image/svg+xml" href="${base}favicon.svg" />`)
    expect(html).toContain(
      `<link rel="icon" type="image/svg+xml" media="(prefers-color-scheme: dark)" href="${base}favicon-dark.svg" />`,
    )
    expect(html).toContain(
      `<meta name="theme-color" media="(prefers-color-scheme: light)" content="${tokens.color.bgContainer}" />`,
    )
    expect(html).toContain(
      `<meta name="theme-color" media="(prefers-color-scheme: dark)" content="${darkTokens.color.bgContainer}" />`,
    )
    expect(html).toContain('<meta name="mobile-web-app-capable" content="yes" />')
    expect(html).toContain('<meta name="apple-mobile-web-app-capable" content="yes" />')
    expect(html).toContain(`<meta name="apple-mobile-web-app-title" content="${brand.name}" />`)
    expect(html).toContain(`<title>${brand.name}</title>`)
    expect(html).toMatch(
      new RegExp(`<link rel="apple-touch-icon" (vite-ignore )?href="${base}icons/apple-touch-icon\\.png" />`),
    )
    expect(html).not.toMatch(/<script(?![^>]*\bsrc=)[^>]*>/)
  })
})
