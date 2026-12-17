// 应用站点 favicon（第 12.12.1 节）：branding.logo；无 Logo 时用主色底 + 标题首字生成 SVG。
import { onPrimaryText, tokens } from '@zeokeel/ui'
import type { SiteBranding } from './manifest.ts'

const HEX = /^#[0-9A-Fa-f]{6}$/

const escapeXml = (s: string) =>
  s.replace(/[<>&"']/g, (c) => ({ '<': '&lt;', '>': '&gt;', '&': '&amp;', '"': '&quot;', "'": '&apos;' })[c] ?? c)

/** 站点 favicon 地址（data URI，只用于 <link rel="icon">，不进入 DOM）。 */
export function faviconHref(b: SiteBranding, title: string): string {
  if (b.logo) return b.logo
  const color = HEX.test(b.primaryColor) ? b.primaryColor : tokens.color.primary
  const fg = onPrimaryText(tokens, color)
  const ch = escapeXml(Array.from(title.trim())[0] ?? '·')
  const svg =
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><rect width="32" height="32" rx="7" fill="${color}"/>` +
    `<text x="16" y="22" font-size="18" text-anchor="middle" fill="${fg}" font-family="sans-serif">${ch}</text></svg>`
  return `data:image/svg+xml,${encodeURIComponent(svg)}`
}
