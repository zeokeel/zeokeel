import { readFileSync } from 'node:fs'
import type { NotificationLink } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { notificationPath } from './links.ts'

// 与后端 workflow.NotificationURL（IM 工作通知的链接，ADR-084）共用同一份用例，保证两边打开的是同一页面。
const fixture = JSON.parse(
  readFileSync(new URL('../../../../../test/fixtures/notification_links.json', import.meta.url), 'utf8'),
) as { cases: Array<{ link: NotificationLink | null; path: string | null }> }

describe('通知链接与后端一致（notification_links.json）', () => {
  it.each(fixture.cases.map((c) => [JSON.stringify(c.link), c] as const))('%s', (_name, c) => {
    expect(notificationPath(c.link) ?? null).toBe(c.path)
  })
})
