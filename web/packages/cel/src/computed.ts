// 仪表盘计算列（ADR-088）：表达式中的变量为各来源的指标别名，类型 double。
import { Environment } from '@marcbachmann/cel-js'

type Program = (ctx: Record<string, unknown>) => unknown

const envs = new Map<string, Environment>()
const programs = new Map<string, Program | Error>()

function envFor(names: readonly string[]): Environment {
  const key = [...names].sort().join(',')
  let env = envs.get(key)
  if (!env) {
    env = new Environment({ homogeneousAggregateLiterals: false })
    for (const n of names) env.registerVariable(n, 'double')
    envs.set(key, env)
  }
  return env
}

function compile(expr: string, names: readonly string[]): Program | Error {
  const key = `${[...names].sort().join(',')}\u0000${expr}`
  let p = programs.get(key)
  if (p === undefined) {
    try {
      const parsed = envFor(names).parse(expr)
      const r = parsed.check()
      p = r.valid ? (parsed as unknown as Program) : new Error(String(r.error ?? '表达式无效'))
    } catch (e) {
      p = e instanceof Error ? e : new Error(String(e))
    }
    programs.set(key, p)
  }
  return p
}

/** checkComputed 以 double 变量编译检查表达式。 */
export function checkComputed(expr: string, names: readonly string[]): { valid: boolean; error?: string } {
  const p = compile(expr, names)
  return p instanceof Error ? { valid: false, error: p.message } : { valid: true }
}

/** evaluateComputed 求值；编译或求值出错、结果不是有限数字时返回 null。 */
export function evaluateComputed(expr: string, vars: Readonly<Record<string, number>>): number | null {
  const p = compile(expr, Object.keys(vars))
  if (p instanceof Error) return null
  try {
    const v = p(vars)
    const n = typeof v === 'bigint' ? Number(v) : v
    return typeof n === 'number' && Number.isFinite(n) ? n : null
  } catch {
    return null
  }
}
