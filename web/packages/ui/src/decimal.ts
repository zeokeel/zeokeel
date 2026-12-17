// decimal / money 的 JSON 表示是十进制字符串（第 5.5.4 节），界面不经过 float64。

const DECIMAL = /^-?\d+(\.\d+)?$/

/** 与后端 inputSchema 的 pattern ^-?\d+(\.\d+)?$ 一致（第 10.4.3 节）。 */
export function isDecimalString(s: string): boolean {
  return DECIMAL.test(s)
}

/** normalizeDecimal 去掉首尾空白与整数部分多余的前导零；不是十进制字符串时返回 undefined。 */
export function normalizeDecimal(s: string): string | undefined {
  const t = s.trim()
  if (!DECIMAL.test(t)) return undefined
  const neg = t.startsWith('-')
  const [int = '0', frac] = (neg ? t.slice(1) : t).split('.')
  const i = int.replace(/^0+(?=\d)/, '')
  return `${neg ? '-' : ''}${i}${frac !== undefined ? `.${frac}` : ''}`
}

const clean = (x: number): number => Number(x.toPrecision(12))

/** percent 字段（0–1）→ 输入框中的百分数。 */
export function toPercentInput(v: number | null | undefined): number | undefined {
  return typeof v === 'number' && Number.isFinite(v) ? clean(v * 100) : undefined
}

/** 输入框中的百分数 → percent 字段（0–1）。 */
export function fromPercentInput(v: number | null | undefined): number | undefined {
  return typeof v === 'number' && Number.isFinite(v) ? clean(v / 100) : undefined
}
