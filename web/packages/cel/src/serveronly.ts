// 只在服务端求值的函数（ADR-090）：工作日函数依赖平台工作日历，前端只声明签名、不实现。
// 列表须与后端 internal/expr/calendar.go 的 ServerOnlyFunctions 一致（Go 测试 TestServerOnlyFunctionsMatchWeb 检查）。
import type { Environment } from '@marcbachmann/cel-js'

export const SERVER_ONLY_FUNCTIONS: readonly string[] = [
  'isWorkday',
  'workdaysBetween',
  'addWorkdays',
  'addWorkHours',
  'workHoursBetween',
]

/** 调用只在服务端求值的函数时抛出；界面据此跳过求值，以保存结果为准。 */
export class ServerOnlyError extends Error {
  constructor(fn: string) {
    super(`${fn} 只在服务端求值`)
    this.name = 'ServerOnlyError'
  }
}

const TS = 'google.protobuf.Timestamp'
const DUR = 'google.protobuf.Duration'

/** registerServerOnly 声明工作日函数（两种参数个数：末参为可选的日历名）。 */
export function registerServerOnly(env: Environment): Environment {
  const sigs: Array<[string, string[], string]> = [
    ['isWorkday', [TS], 'bool'],
    ['workdaysBetween', [TS, TS], 'int'],
    ['addWorkdays', [TS, 'int'], TS],
    ['addWorkHours', [TS, DUR], TS],
    ['workHoursBetween', [TS, TS], DUR],
  ]
  let e = env
  for (const [name, args, ret] of sigs) {
    const fail = () => {
      throw new ServerOnlyError(name)
    }
    e = e
      .registerFunction(`${name}(${args.join(', ')}): ${ret}`, fail)
      .registerFunction(`${name}(${[...args, 'string'].join(', ')}): ${ret}`, fail)
  }
  return e
}

/** usesServerOnlyFunction 按词法报告表达式是否调用这些函数（跳过字符串字面量与字段选择，同后端 UsesServerOnlyFunction）。 */
export function usesServerOnlyFunction(src: string): boolean {
  let prevDot = false
  for (let i = 0; i < src.length; ) {
    const c = src[i] as string
    if (c === '"' || c === "'") {
      let j = i + 1
      while (j < src.length && src[j] !== c) j += src[j] === '\\' ? 2 : 1
      i = j + 1
      prevDot = false
    } else if (c === '.') {
      prevDot = true
      i++
    } else if (/\s/.test(c)) {
      i++
    } else if (/[A-Za-z_]/.test(c)) {
      let j = i + 1
      while (j < src.length && /[A-Za-z0-9_]/.test(src[j] as string)) j++
      if (!prevDot && SERVER_ONLY_FUNCTIONS.includes(src.slice(i, j))) return true
      prevDot = false
      i = j
    } else {
      prevDot = false
      i++
    }
  }
  return false
}
