// 十进制字符串的精确加法（decimal / money 字段为字符串，第 5.5.4 节）：明细合计与汇总预览用，避免浮点误差。

const DEC = /^([+-]?)(\d*)(?:\.(\d*))?$/

/** toScaled：十进制字符串 → 按 scale 位小数放大后的整数（超出的小数位按银行家舍入）；不合法时 undefined。 */
function toScaled(v: string, scale: number): bigint | undefined {
  const m = DEC.exec(v.trim())
  if (!m || (m[2] === '' && (m[3] ?? '') === '')) return undefined
  const sign = m[1] === '-' ? -1n : 1n
  const frac = m[3] ?? ''
  const head = BigInt((m[2] || '0') + frac.slice(0, scale).padEnd(scale, '0'))
  const rest = frac.slice(scale)
  let n = head
  if (rest !== '' && /[1-9]/.test(rest)) {
    const first = Number(rest[0])
    const tail = /[1-9]/.test(rest.slice(1))
    if (first > 5 || (first === 5 && (tail || n % 2n === 1n))) n += 1n
  }
  return sign * n
}

function fromScaled(n: bigint, scale: number): string {
  const neg = n < 0n
  const s = (neg ? -n : n).toString().padStart(scale + 1, '0')
  const out = scale === 0 ? s : `${s.slice(0, -scale)}.${s.slice(-scale)}`
  return neg ? `-${out}` : out
}

/** addDecimals：十进制字符串求和，结果保留 scale 位小数；忽略不合法的值。 */
export function addDecimals(values: readonly string[], scale: number): string {
  let sum = 0n
  for (const v of values) sum += toScaled(v, scale) ?? 0n
  return fromScaled(sum, scale)
}
