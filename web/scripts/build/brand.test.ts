import { mkdtempSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import {
  brandAssetURLs,
  brandIndexHtml,
  brandManifest,
  defaultBrandAssetsDir,
  defaultBrandDir,
  loadBrand,
  manifestColors,
} from './brand.ts'

describe('brand 品牌目录', () => {
  const brand = loadBrand()

  it('brand.json 必填字段齐全', () => {
    expect(brand.name.trim()).not.toBe('')
    expect(brand.shortName.length).toBeLessThanOrEqual(12)
    expect(brand.id.trim()).not.toBe('')
    expect(brand.tagline).toBeTruthy()
    expect(brand.subTagline).toBeTruthy()
  })

  it('生成 console / mobile 两份 manifest：作用域、名称、标语与颜色来自品牌配置', () => {
    const c = brandManifest(brand, 'console') as Record<string, unknown>
    const m = brandManifest(brand, 'mobile') as Record<string, unknown>
    expect(c).toMatchObject({
      id: '/',
      name: brand.name,
      short_name: brand.shortName,
      description: brand.tagline,
      scope: '/',
      start_url: '/',
      theme_color: manifestColors.theme,
      background_color: manifestColors.background,
    })
    expect(m).toMatchObject({ id: '/m/', name: brand.name, description: brand.tagline, scope: '/m/', start_url: '/m/' })
    expect((c.user_preferences as { color_scheme: { dark: unknown } }).color_scheme.dark).toEqual({
      theme_color: manifestColors.darkTheme,
      background_color: manifestColors.darkBackground,
    })
    expect((c.icons as Array<{ src: string }>).map((i) => i.src)).toEqual([
      '/icons/icon.svg',
      '/icons/icon-192.png',
      '/icons/icon-512.png',
      '/icons/maskable-512.png',
    ])
  })

  it('移动端 base=/m/ 时品牌资源 URL 加 /m/ 前缀（manifest、图标、启动图）', () => {
    const html = brandIndexHtml(
      '<link rel="manifest" href="/manifest.webmanifest" /><link rel="icon" href="/favicon.svg" /><link rel="apple-touch-icon" href="/icons/apple-touch-icon.png" /><link rel="apple-touch-startup-image" href="/splash/750x1334-light.png" />',
      brand,
      '/m/',
    )
    expect(html).toContain('href="/m/manifest.webmanifest"')
    expect(html).toContain('href="/m/favicon.svg"')
    expect(html).toContain('href="/m/icons/apple-touch-icon.png"')
    expect(html).toContain('href="/m/splash/750x1334-light.png"')
    expect(
      brandIndexHtml('<link rel="icon" media="(prefers-color-scheme: dark)" href="/favicon-dark.svg" />', brand, '/m/'),
    ).toContain('href="/m/favicon-dark.svg"')
    expect(brandIndexHtml('<link rel="icon" href="/logo-mark.svg" />', brand, '/m/')).toContain(
      'href="/m/logo-mark.svg"',
    )
    expect(brandIndexHtml('<link rel="manifest" href="/manifest.webmanifest" />', brand)).toContain(
      'href="/manifest.webmanifest"',
    )
  })

  it('入口页占位符按品牌名替换并转义', () => {
    const html = brandIndexHtml('<title>%BRAND_NAME%</title><meta content="%BRAND_NAME%" />', brand)
    expect(html).toBe(`<title>${brand.name}</title><meta content="${brand.name}" />`)
    expect(brandIndexHtml('<title>%BRAND_NAME%</title>', { ...brand, name: 'A&B<"x">' })).toBe(
      '<title>A&amp;B&lt;&quot;x&quot;&gt;</title>',
    )
  })

  it('品牌插件提供浅/暗源 logo、派生透明标记、深浅色 favicon 与图标', () => {
    const consoleURLs = brandAssetURLs({ app: 'console' })
    for (const u of [
      '/logo.svg',
      '/logo-dark.svg',
      '/logo-mark.svg',
      '/favicon.svg',
      '/favicon-dark.svg',
      '/manifest.webmanifest',
    ]) {
      expect(consoleURLs).toContain(u)
    }
    expect(consoleURLs.some((u) => u.startsWith('/splash/'))).toBe(false)
    const mobileURLs = brandAssetURLs({ app: 'mobile' })
    expect(mobileURLs).toContain('/manifest.webmanifest')
    expect(mobileURLs.some((u) => u.startsWith('/splash/'))).toBe(true)
    for (const u of [...consoleURLs, ...mobileURLs.filter((u) => !u.startsWith('/splash/'))]) {
      if (u === '/manifest.webmanifest') continue
      const fromSource = u === '/logo.svg' || u === '/logo-dark.svg'
      const rel =
        u === '/logo.svg'
          ? 'logo.svg'
          : u === '/logo-dark.svg'
            ? 'logo-dark.svg'
            : u === '/favicon.svg'
              ? 'icons/favicon.svg'
              : u === '/favicon-dark.svg'
                ? 'icons/favicon-dark.svg'
                : u.slice(1)
      expect(() => readFileSync(join(fromSource ? defaultBrandDir : defaultBrandAssetsDir, rel))).not.toThrow()
    }
  })

  it('品牌源目录只放 brand.json 与两张源 logo；派生图标在构建产物目录', () => {
    for (const p of ['brand.json', 'logo.svg', 'logo-dark.svg']) {
      expect(() => readFileSync(join(defaultBrandDir, p))).not.toThrow()
    }
    for (const p of ['logo-mark.svg', 'icons/favicon.svg', 'icons/favicon-dark.svg', 'icons/icon.svg']) {
      expect(() => readFileSync(join(defaultBrandAssetsDir, p))).not.toThrow()
    }
    expect(() => readFileSync(join(defaultBrandDir, 'i18n/zh-CN.json'))).toThrow()
    for (const icon of brandManifest(brand, 'console').icons as Array<{ src: string }>) {
      const rel = icon.src.replace(/^\/icons\//, '')
      expect(() => readFileSync(join(defaultBrandAssetsDir, 'icons', rel))).not.toThrow()
    }
  })

  it('缺少必填字段时报错', () => {
    const dir = mkdtempSync(join(tmpdir(), 'brand-'))
    writeFileSync(join(dir, 'brand.json'), JSON.stringify({ id: 'x', name: '' }))
    expect(() => loadBrand(dir)).toThrow(/缺少必填字段/)
  })
})
