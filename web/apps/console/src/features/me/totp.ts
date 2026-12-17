/** TOTP 验证码：6 位数字（允许中间空格）。 */
export function normalizeTotpCode(s: string): string | undefined {
  const c = s.replace(/\s+/g, '')
  return /^\d{6}$/.test(c) ? c : undefined
}
