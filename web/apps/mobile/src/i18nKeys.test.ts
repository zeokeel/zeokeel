// 守卫：移动端用到的文案键在移动端加载的资源（@zeokeel/i18n createI18n + 可安装应用文案，pwa/i18n.ts）中都存在，界面不出现原始键（ADR-290）。
// 控制台的懒加载文案（apps/console/**/i18n*.ts）移动端不会加载，移动端用到的键必须放在 @zeokeel/i18n 中。
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { assistantThread } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { createMobileI18n } from './pwa/i18n.ts'

const ROOT = fileURLToPath(new URL('.', import.meta.url))

function sources(dir: string): string[] {
  const out: string[] = []
  for (const name of readdirSync(dir)) {
    const p = join(dir, name)
    if (statSync(p).isDirectory()) out.push(...sources(p))
    else if (/\.tsx?$/.test(name) && !/\.test\.tsx?$/.test(name) && name !== 'testing.tsx') out.push(p)
  }
  return out
}

/** 源码中 t('a.b.c') / t("a.b.c") 的字面量键（模板字符串的动态键另行枚举）。 */
function literalKeys(): Map<string, string> {
  const keys = new Map<string, string>()
  const re = /\bt\(\s*['"]([A-Za-z][\w-]*(?:\.[\w-]+)+)['"]/g
  for (const f of sources(ROOT)) {
    const text = readFileSync(f, 'utf8')
    for (const m of text.matchAll(re)) if (m[1] && !keys.has(m[1])) keys.set(m[1], f.slice(ROOT.length))
  }
  return keys
}

/** 共享归约返回的动态键（步骤状态）。 */
function dynamicKeys(): string[] {
  const { toolStatusKey } = assistantThread
  const statuses = ['started', 'ok', 'error', 'waiting_user', 'pending', 'skipped'] as const
  const pending = [undefined, 'confirmation', 'approval', 'incomplete'] as const
  const skip = [undefined, 'budget_exhausted', 'max_tokens', 'refusal'] as const
  const out = new Set<string>()
  for (const status of statuses)
    for (const pendingType of pending)
      for (const skipReasonKey of skip)
        out.add(
          toolStatusKey({
            status,
            ...(pendingType ? { pendingType } : {}),
            ...(skipReasonKey ? { skipReasonKey } : {}),
          } as Parameters<typeof toolStatusKey>[0]),
        )
  // 会话列表上的任务状态（B7，ADR-369）
  for (const s of [
    'queued',
    'running',
    'waiting_user',
    'waiting_approval',
    'waiting_external',
    'blocked',
    'done',
    'failed',
    'cancelled',
    'x',
  ])
    out.add(`mobile.assistant.taskState.${assistantThread.taskStateKey(s)}`)
  return [...out]
}

describe('移动端文案键都在移动端资源中', () => {
  for (const lng of ['zh-CN', 'en-US']) {
    it(lng, async () => {
      const i18n = await createMobileI18n(lng)
      const has = (k: string) => i18n.exists(k) || i18n.exists(`${k}_other`) || i18n.exists(`${k}_one`)
      const missing = [
        ...[...literalKeys()].filter(([k]) => !has(k)).map(([k, f]) => `${k} ← ${f}`),
        ...dynamicKeys()
          .filter((k) => !has(k))
          .map((k) => `${k} ← toolStatusKey`),
      ]
      expect(missing).toEqual([])
    })
  }
})
