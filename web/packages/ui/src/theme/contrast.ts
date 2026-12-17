/** 解析 #RGB / #RRGGBB 为 0–255 的三元组；非法时报错。 */
export function parseHex(hex: string): [number, number, number] {
  const m = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(hex.trim())
  if (!m?.[1]) throw new Error(`非法颜色：${hex}（只接受 #RGB 或 #RRGGBB）`)
  const h = m[1].length === 3 ? [...m[1]].map((x) => x + x).join('') : m[1]
  return [0, 2, 4].map((i) => Number.parseInt(h.slice(i, i + 2), 16)) as [number, number, number]
}

/** WCAG 2.2 相对亮度。 */
export function relativeLuminance(hex: string): number {
  const [r, g, b] = parseHex(hex).map((v) => {
    const c = v / 255
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  }) as [number, number, number]
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}

/** 两色对比度（1–21），与顺序无关。 */
export function contrastRatio(a: string, b: string): number {
  const la = relativeLuminance(a)
  const lb = relativeLuminance(b)
  return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05)
}

/** 两色按比例混合（ratio 为 b 的占比，0–1），返回 #RRGGBB。 */
export function mixHex(a: string, b: string, ratio: number): string {
  const pa = parseHex(a)
  const pb = parseHex(b)
  const h = (i: 0 | 1 | 2) =>
    Math.round(pa[i] + (pb[i] - pa[i]) * ratio)
      .toString(16)
      .padStart(2, '0')
  return `#${h(0)}${h(1)}${h(2)}`.toUpperCase()
}

/** 把前景色向白色提亮，直到与背景对比度 ≥ min（暗色主题下的品牌主色）。 */
export function liftToContrast(fg: string, bg: string, min: number): string {
  if (contrastRatio(fg, bg) >= min) return fg
  for (let r = 0.05; r <= 1; r += 0.05) {
    const c = mixHex(fg, '#FFFFFF', r)
    if (contrastRatio(c, bg) >= min) return c
  }
  return '#FFFFFF'
}
