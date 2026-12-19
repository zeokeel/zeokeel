import { readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import {
  BUILTIN_BACKGROUNDS,
  BUILTIN_BOUNDS,
  backgroundImageUrl,
  type ColorScheme,
  compositeHex,
  contrastRatio,
  FILTERED_LAYERS,
  GLASS,
  glassLevels,
  glassTints,
  parseHex,
  saturateHex,
  surfaceTexts,
  themeTokens,
} from '@zeokeel/ui'
import { describe, expect, it } from 'vitest'

// 内置矢量背景（ADR-436）：独立静态文件（不进入口包），每张 ≤ 10 KB；只用十六进制颜色，且全部落在声明的界限内；
// 每张背景的浅、深两版上，玻璃层（侧栏、内容层、下拉、对话框）上的文字对比度 ≥ 4.5:1。
const dir = fileURLToPath(new URL('../../../public/backgrounds/', import.meta.url))
const SCHEMES: ColorScheme[] = ['light', 'dark']

/** SVG 里出现的全部颜色（只允许 #RRGGBB）。 */
function svgColors(svg: string): string[] {
  return [...svg.matchAll(/#[0-9A-Fa-f]{6}\b/g)].map((m) => m[0].toUpperCase())
}

/** 逐通道是否落在 [lo, hi] 内（任何 α 合成都是这些颜色的凸组合，因此整张图的像素也在界限内）。 */
function within(c: string, lo: string, hi: string): boolean {
  const [x, a, b] = [parseHex(c), parseHex(lo), parseHex(hi)]
  return x.every((v, i) => v >= (a[i] as number) && v <= (b[i] as number))
}

describe('内置矢量背景', () => {
  for (const bg of BUILTIN_BACKGROUNDS) {
    for (const scheme of SCHEMES) {
      const name = `${bg.id}-${scheme}`
      const file = join(dir, `${name}.svg`)
      const svg = readFileSync(file, 'utf8')
      const t = themeTokens(scheme)
      const [lo, hi] = BUILTIN_BOUNDS[bg.id][scheme]

      it(`${name}：独立文件 ≤ 10 KB，地址与文件名一致`, () => {
        expect(statSync(file).size).toBeLessThanOrEqual(10 * 1024)
        expect(backgroundImageUrl(`builtin:${bg.id}`, scheme)).toBe(`/backgrounds/${name}.svg`)
        expect(svg.startsWith('<svg aria-hidden="true" xmlns="http://www.w3.org/2000/svg"')).toBe(true) // 装饰图：读屏忽略
        expect(svg).toContain('preserveAspectRatio="xMidYMid slice"')
      })
      it(`${name}：没有脚本、外部引用、非十六进制颜色`, () => {
        expect(svg).not.toMatch(/<script|<image|<foreignObject|href=|@import|url\((?!#)/i)
        expect(svg).not.toMatch(/rgba?\(|hsla?\(|(fill|stroke|stop-color)="(?!url\(#|#|none)/i)
      })
      it(`${name}：全部颜色落在声明的界限 ${lo}–${hi} 内`, () => {
        const colors = svgColors(svg)
        expect(colors.length).toBeGreaterThan(1)
        for (const c of colors) expect(within(c, lo, hi), c).toBe(true)
      })
      it(`${name}：低饱和（每种颜色的通道差 ≤ 24）`, () => {
        for (const c of svgColors(svg)) {
          const ch = parseHex(c)
          expect(Math.max(...ch) - Math.min(...ch), c).toBeLessThanOrEqual(24)
        }
      })
      it(`${name}：玻璃层与敞开区域上的文字（正文、次要、辅助、链接）≥ 4.5:1`, () => {
        const lv = glassLevels(t, [lo, hi])
        const blurred = [lo, hi].map((x) => saturateHex(x, GLASS[scheme].saturate))
        for (const surface of ['shell', 'sheet', 'menu', 'panel', 'open'] as const) {
          for (const tint of glassTints(t)[surface]) {
            // 内容层与敞开区域（AI 首页、对话页里直接压在背景上的问候、分组标题）没有滤镜（ADR-478）
            for (const u of FILTERED_LAYERS.includes(surface) ? blurred : [lo, hi]) {
              const c = compositeHex(tint, u, lv[surface])
              for (const text of surfaceTexts(t, surface)) {
                expect(contrastRatio(text, c), `${surface} ${text} on ${c}`).toBeGreaterThanOrEqual(4.5)
              }
            }
          }
        }
      })
      it(`${name}：背景能看出来（侧栏 ≤ 72%、AI 首页敞开区域 ≤ 45%）；内容层按 ADR-478 为近实底`, () => {
        const lv = glassLevels(t, [lo, hi])
        expect(lv.shell).toBeLessThanOrEqual(72)
        expect(lv.open).toBeLessThanOrEqual(45)
        expect(lv.sheet).toBeGreaterThanOrEqual(GLASS[scheme].floor.sheet)
      })
    }
  }
})
