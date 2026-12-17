// @zeokeel/brand：前端读取构建期生成的当前品牌数据（brands/<brand>/brand.json → brand.gen.json，见 brands/README.md、ADR-449）。
// 品牌配置与 i18n 文案来自品牌生成物；由 id/name 派生的技术标识（headers、bundle 格式、storage key 前缀、DSL 前缀等）。
// OEM 切换品牌后通过 CMake 重新生成并同步静态标识。
import raw from './brand.gen.json'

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

export interface BrandCopy {
  product: string
  tagline: string
  subTagline: string
  assistantName: string
  poweredBy: string
  extensionName: string
  extensionPin: string
  extensionDetect: string
}

export type BrandLocale = 'zh-CN' | 'en-US'

const rawBrand = raw as { brand: BrandConfig; i18n: Record<BrandLocale, BrandCopy> }

export const brand: BrandConfig = rawBrand.brand

export const brandCopy: Record<BrandLocale, BrandCopy> = rawBrand.i18n

const upper = brand.id.toUpperCase()

/** 由品牌 id/name 派生的技术标识（与后端 brand 包、tools/brandapply 的规则一致）。 */
export const brandIds = {
  id: brand.id,
  name: brand.name,
  upper,
  envPrefix: `${upper}_`,
  rolePrefix: `${brand.id}_`,
  sessionPrefix: `${brand.id}.`,
  packageScope: `@${brand.id}`,
  dslPrefix: `x-${brand.id}-`,
  callDefault: `${brand.id}:1.0.0@default`,
  bundlePrefix: `${brand.id}.app-bundle/`,
  bundleFormat: (version: string) => `${brand.id}.app-bundle/${version}`,
  sealedPrefix: `${brand.id}-sealed:`,
  eventSourceScheme: `${brand.id}://`,
  envHeader: `${brand.name}-Env`,
  actAsHeader: `${brand.name}-Act-As`,
  replayedHeader: `${brand.name}-Replayed`,
  signatureHeader: `X-${brand.name}-Signature`,
  metricPrefix: `${brand.id}_`,
  configFile: `${brand.id}.yaml`,
  storageKey: (suffix: string) => `${brand.id}.${suffix}`,
} as const

/** 品牌 logo 的站点路径：两张源 logo（浅/暗）与构建期派生的透明标记；由 Vite 品牌插件提供（见 brands/README.md）。 */
export const brandLogos = {
  light: '/logo.svg',
  dark: '/logo-dark.svg',
  mark: '/logo-mark.svg',
} as const
