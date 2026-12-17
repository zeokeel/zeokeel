// CSP 违规监听（第 16.2 节、第 17.1 节"安全测试"）：每个页面（含新标签页、确认页）都监听
// securitypolicyviolation 事件，出现任何一次违规，用例即失败。
import type { BrowserContext } from '@playwright/test'

export interface CspViolation {
  url: string
  directive: string
  blockedURI: string
  sourceFile: string
  line: number
  sample: string
}

const BINDING = '__zeokeelCspViolation'

/** 在浏览器上下文的每个页面注入监听器（必须在打开页面之前调用）。 */
export async function watchCsp(context: BrowserContext): Promise<CspViolation[]> {
  const violations: CspViolation[] = []
  await context.exposeBinding(BINDING, (_source, v: CspViolation) => {
    violations.push(v)
  })
  await context.addInitScript((name) => {
    const report = (e: SecurityPolicyViolationEvent) => {
      const fn = (window as unknown as Record<string, (v: unknown) => void>)[name]
      fn?.({
        url: location.href,
        directive: e.effectiveDirective || e.violatedDirective,
        blockedURI: e.blockedURI,
        sourceFile: e.sourceFile,
        line: e.lineNumber,
        sample: e.sample,
      })
    }
    // 捕获阶段注册在 document 上：元素上触发的违规会冒泡到 document
    document.addEventListener('securitypolicyviolation', report, true)
  }, BINDING)
  return violations
}

export function formatViolations(vs: readonly CspViolation[]): string {
  return vs
    .map((v) => `${v.directive} 阻止了 ${v.blockedURI || '(inline)'}（页面 ${v.url}，${v.sourceFile}:${v.line}）`)
    .join('\n')
}
