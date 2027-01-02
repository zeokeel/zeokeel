import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { extname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import type { Plugin } from 'vite'

// 品牌插件（第 12.14 节、brands/README.md、ADR-449）：从品牌源目录 brands/<brand>/ 读取 brand.json 与两张源 logo，
// 从构建期派生产物目录（CMake 生成）读取 logo-mark、图标与启动图，生成 manifest.webmanifest、替换 index.html 的
// %BRAND_NAME%，并在 dev/build 中提供 /logo*.svg、/favicon*.svg、/icons/*、/splash/*。
// 品牌只有一个来源：切换品牌源目录（ZEOKEEL_BRAND_DIR）与派生产物目录（ZEOKEEL_BRAND_ASSETS_DIR）即可，不需要改 app 代码。

export interface BrandConfig {
  id: string
  name: string
  shortName: string
  description: string
  tagline: string
  subTagline: string
  assistantName?: string
  docCreator?: string
  extensionName?: string
  extensionDescription?: string
  mailFrom?: string
  totpIssuer?: string
  webauthnRPDisplayName?: string
  oauthClientName?: string
  dwsAgentProduct?: string
  ilinkBotAgent?: string
  userAgent?: string
}

export type BrandApp = 'console' | 'mobile'

export const defaultBrandDir = fileURLToPath(new URL('../../../brands/official/', import.meta.url))
export const defaultBrandAssetsDir = fileURLToPath(new URL('../../../build/brand/official/', import.meta.url))

// 与 @zeokeel/ui 设计 token 的颜色一致：标题栏 = bgContainer，启动页 = bgLayout，深色另给一套。
// （web/apps/console/src/pwaManifest.test.ts 断言这些值与 tokens 相等。）
export const manifestColors = {
  theme: '#FFFFFF',
  background: '#F5F6F8',
  darkTheme: '#171A21',
  darkBackground: '#0F1115',
} as const

const REQUIRED: Array<keyof BrandConfig> = ['id', 'name', 'shortName', 'description', 'tagline', 'subTagline']

/** loadBrand 读取品牌源 brand.json 并校验必填字段；默认目录可用 ZEOKEEL_BRAND_DIR 覆盖（OEM 构建）。 */
export function loadBrand(dir: string = process.env.ZEOKEEL_BRAND_DIR || defaultBrandDir): BrandConfig {
  const file = join(dir, 'brand.json')
  const raw = JSON.parse(readFileSync(file, 'utf8')) as Partial<BrandConfig>
  for (const k of REQUIRED) {
    if (typeof raw[k] !== 'string' || !raw[k]?.trim()) throw new Error(`brand: ${file} 缺少必填字段 ${k}`)
  }
  return raw as BrandConfig
}

/** brandManifest 生成 PWA manifest（桌面端作用域 /，移动端 /m/；名称/标语来自品牌配置）。 */
export function brandManifest(brand: BrandConfig, app: BrandApp): Record<string, unknown> {
  const scope = app === 'mobile' ? '/m/' : '/'
  return {
    id: scope,
    name: brand.name,
    short_name: brand.shortName,
    description: brand.tagline,
    lang: 'zh-CN',
    dir: 'ltr',
    start_url: scope,
    scope,
    display: 'standalone',
    theme_color: manifestColors.theme,
    background_color: manifestColors.background,
    user_preferences: {
      color_scheme: {
        dark: { theme_color: manifestColors.darkTheme, background_color: manifestColors.darkBackground },
      },
    },
    categories: ['business', 'productivity'],
    icons: [
      { src: '/icons/icon.svg', sizes: 'any', type: 'image/svg+xml', purpose: 'any' },
      { src: '/icons/icon-192.png', sizes: '192x192', type: 'image/png', purpose: 'any' },
      { src: '/icons/icon-512.png', sizes: '512x512', type: 'image/png', purpose: 'any' },
      { src: '/icons/maskable-512.png', sizes: '512x512', type: 'image/png', purpose: 'maskable' },
    ],
  }
}

/** brandIndexHtml 用品牌名替换入口页占位符（%BRAND_NAME%），并按构建 base 改写品牌资源 URL（移动端 /m/）。 */
export function brandIndexHtml(html: string, brand: BrandConfig, base = '/'): string {
  const escaped = brand.name
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
  let out = html.replaceAll('%BRAND_NAME%', escaped)
  if (base !== '/') {
    const prefix = base.endsWith('/') ? base : `${base}/`
    // 品牌资源不在 public/ 中，Vite 不会自动为它们加 base；这里只改写插件自己提供的固定路径。
    out = out.replace(
      /(href=")\/(?=(?:manifest\.webmanifest|favicon(?:-dark)?\.svg|logo(?:-mark|-dark)?\.svg|icons\/|splash\/))/g,
      `$1${prefix}`,
    )
  }
  return out
}

const MIME: Record<string, string> = {
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.webmanifest': 'application/manifest+json; charset=utf-8',
}

interface BrandAsset {
  /** 站点根下路径（如 /icons/icon-192.png） */
  url: string
  /** 写入构建产物的相对路径（如 icons/icon-192.png） */
  fileName: string
  source: Buffer
  type: string
}

function collectAssets(
  brandDir: string,
  assetsDir: string,
  app: BrandApp,
  brand: BrandConfig,
): Map<string, BrandAsset> {
  const out = new Map<string, BrandAsset>()
  const add = (url: string, abs: string) => {
    const type = MIME[extname(abs)] ?? 'application/octet-stream'
    out.set(url, { url, fileName: url.slice(1), source: readFileSync(abs), type })
  }
  // 品牌 logo：两张源 SVG（浅/暗）来自品牌源目录；透明标记、favicon、图标来自构建期派生产物目录。
  add('/logo.svg', join(brandDir, 'logo.svg'))
  add('/logo-dark.svg', join(brandDir, 'logo-dark.svg'))
  add('/logo-mark.svg', join(assetsDir, 'logo-mark.svg'))
  add('/favicon.svg', join(assetsDir, 'icons/favicon.svg'))
  add('/favicon-dark.svg', join(assetsDir, 'icons/favicon-dark.svg'))
  for (const name of readdirSync(join(assetsDir, 'icons')).sort()) {
    if (name === 'favicon.svg' || name === 'favicon-dark.svg') continue
    add(`/icons/${name}`, join(assetsDir, 'icons', name))
  }
  add('/manifest.webmanifest', join(brandDir, 'brand.json'))
  const manifest = out.get('/manifest.webmanifest')
  if (!manifest) throw new Error('生成品牌资源缺少 manifest.webmanifest')
  manifest.source = Buffer.from(`${JSON.stringify(brandManifest(brand, app), null, 2)}\n`)
  out.set('/manifest.webmanifest', manifest)
  if (app === 'mobile') {
    const splashDir = join(assetsDir, 'splash')
    if (existsSync(splashDir)) {
      for (const name of readdirSync(splashDir).sort()) {
        if (name.endsWith('.png')) add(`/splash/${name}`, join(splashDir, name))
      }
    }
  }
  return out
}

export interface BrandPluginOptions {
  app: BrandApp
  brandDir?: string
  brandAssetsDir?: string
}

/** brandAssetURLs 返回品牌插件在 dev/build 中提供的全部站点路径（测试用）。 */
export function brandAssetURLs(opts: BrandPluginOptions): string[] {
  const brandDir = opts.brandDir ?? process.env.ZEOKEEL_BRAND_DIR ?? defaultBrandDir
  const assetsDir = opts.brandAssetsDir ?? process.env.ZEOKEEL_BRAND_ASSETS_DIR ?? defaultBrandAssetsDir
  const brand = loadBrand(brandDir)
  return [...collectAssets(brandDir, assetsDir, opts.app, brand).values()].map((a) => a.url).sort()
}

/**
 * brandPlugin 在 Vite dev/build 中提供品牌资源与品牌占位符替换：
 * - transformIndexHtml：%BRAND_NAME% → brand.name；
 * - configureServer：按站点根路径（含 base）提供 favicon/icons/splash/manifest；
 * - generateBundle：把同样内容写入构建产物（随后由 Go embed 打进二进制）。
 */
export function brandPlugin(opts: BrandPluginOptions): Plugin {
  const brandDir = opts.brandDir ?? process.env.ZEOKEEL_BRAND_DIR ?? defaultBrandDir
  const assetsDir = opts.brandAssetsDir ?? process.env.ZEOKEEL_BRAND_ASSETS_DIR ?? defaultBrandAssetsDir
  const brand = loadBrand(brandDir)
  const assets = collectAssets(brandDir, assetsDir, opts.app, brand)
  let base = '/'
  return {
    name: 'zeokeel-brand',
    configResolved(config) {
      base = config.base || '/'
    },
    transformIndexHtml(html) {
      return brandIndexHtml(html, brand, base)
    },
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        const path = (req.url ?? '').split('?')[0] ?? '/'
        let url = path
        if (base !== '/' && url.startsWith(base)) url = `/${url.slice(base.length)}`
        if (base === '/' && url.startsWith('/m/')) url = url.slice(2)
        const asset = assets.get(url)
        if (!asset) return next()
        res.statusCode = 200
        res.setHeader('Content-Type', asset.type)
        res.setHeader('Cache-Control', 'no-cache')
        res.end(asset.source)
      })
    },
    generateBundle() {
      for (const asset of assets.values()) {
        this.emitFile({ type: 'asset', fileName: asset.fileName, source: asset.source })
      }
    },
  }
}
