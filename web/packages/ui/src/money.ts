// 金额与计数的统一展示（ADR-212）：千分位、金额固定两位小数；不依赖 locale，便于测试与守卫。
// 计算在微元（6 位小数）整数上完成，避免 0.005 这类浮点边界的四舍五入偏差。

const CURRENCY_SYMBOLS: Readonly<Record<string, string>> = { CNY: '¥', USD: '$', EUR: '€', JPY: '¥', GBP: '£' }

export const MONEY_EMPTY = '—'

function groupThousands(int: string): string {
  return int.replace(/\B(?=(\d{3})+(?!\d))/g, ',')
}

function symbolOf(currency: string): string {
  return CURRENCY_SYMBOLS[currency] ?? `${currency} `
}

export interface MoneyOptions {
  /** 单价（每百万 tokens 等）：最多 4 位小数、至少 2 位。 */
  unitPrice?: boolean
}

/**
 * formatMoney：金额 → 「¥50,000.00」。非零但不足一分显示「< ¥0.01」；负数「-¥1,234.50」；
 * 接受数值或十进制字符串；非法值显示「—」。
 */
export function formatMoney(amount: number | string, currency: string, opts: MoneyOptions = {}): string {
  const n = typeof amount === 'number' ? amount : Number(amount)
  if (!Number.isFinite(n)) return MONEY_EMPTY
  const neg = n < 0
  const [intPart = '0', fracPart = ''] = Math.abs(n).toFixed(6).split('.')
  const micros = BigInt(intPart + fracPart.padEnd(6, '0'))
  const symbol = symbolOf(currency)
  const sign = neg ? '-' : ''
  if (opts.unitPrice) {
    const units = (micros + 50n) / 100n // 4 位小数
    const whole = units / 10_000n
    let frac = (units % 10_000n).toString().padStart(4, '0')
    frac = frac.replace(/0{1,2}$/, '').padEnd(2, '0')
    return `${units === 0n ? '' : sign}${symbol}${groupThousands(whole.toString())}.${frac}`
  }
  const cents = (micros + 5_000n) / 10_000n
  if (cents === 0n && micros > 0n) return neg ? `> -${symbol}0.01` : `< ${symbol}0.01`
  const whole = cents / 100n
  const frac = (cents % 100n).toString().padStart(2, '0')
  return `${cents === 0n ? '' : sign}${symbol}${groupThousands(whole.toString())}.${frac}`
}

/** formatCount：整数千分位（tokens、次数、人数）；小数截断；非法值「—」。 */
export function formatCount(n: number): string {
  if (!Number.isFinite(n)) return MONEY_EMPTY
  const v = Math.trunc(n)
  const s = groupThousands(String(Math.abs(v)))
  return v < 0 ? `-${s}` : s
}
