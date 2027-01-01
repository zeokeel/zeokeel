// 真实模型并发评测（本地/手动）：三个本地账号各自在独立的浏览器上下文里同时发消息，任务在服务端并行执行；
// 断言三人都得到正确答案，且三个任务在时间上确实重叠（不是靠排队逐个完成）。
import type { Browser, BrowserContext, Page } from '@playwright/test'
import { liveEnabled, liveUser, loginViaUI, newConversation, sendMessage, waitTask } from '../../support/live.ts'
import type { LiveUser } from '../../support/live.ts'
import { expect, realTest as test } from '../../support/real.ts'

interface TaskCase {
  name: string
  prompt: string
  want: string
}

const cases: TaskCase[] = [
  { name: 'alice', prompt: '请只回答数字：128 × 64 等于多少？不要解释，不要提问。', want: '8192' },
  { name: 'bob', prompt: '请只回答数字：一周（7 天）共有多少分钟？不要解释，不要提问。', want: '10080' },
  { name: 'carol', prompt: '请只回答数字：1000 减去 379 等于多少？不要解释，不要提问。', want: '621' },
]

test.describe('真实模型并发', () => {
  test('三个员工同时对话：全部答对且任务时间重叠 @real', async ({ browser, baseURL }) => {
    test.skip(!liveEnabled, '需要 ZEOKEEL_E2E_LIVE_MODEL=1')
    test.skip(!baseURL, '缺少 baseURL')
    if (!baseURL) return
    test.setTimeout(300_000)

    const prepared: Array<{ ctx: BrowserContext; page: Page; user: LiveUser; c: TaskCase }> = []
    try {
      for (const c of cases) {
        const user = liveUser(c.name)
        test.skip(!user, `缺少测试账号 ${c.name}（.env）`)
        if (!user) return
        const ctx = await browser.newContext({
          baseURL,
          locale: 'zh-CN',
          timezoneId: 'Asia/Shanghai',
          viewport: { width: 1440, height: 900 },
        })
        const page = await ctx.newPage()
        await loginViaUI(page, user)
        await newConversation(page)
        prepared.push({ ctx, page, user, c })
      }

      const results = await Promise.all(
        prepared.map(async ({ page, c, user }) => {
          const start = Date.now()
          await sendMessage(page, c.prompt)
          const reply = await waitTask(page, `${c.name} 并发任务`, 240_000)
          return { name: c.name, user: user.username, prompt: c.prompt, want: c.want, reply, start, end: Date.now() }
        }),
      )

      for (const r of results) {
        expect(r.reply, `${r.name} (${r.user}) 的回答：${r.reply}`).toContain(r.want)
      }
      const maxStart = Math.max(...results.map((r) => r.start))
      const minEnd = Math.min(...results.map((r) => r.end))
      expect(maxStart, `三个任务应同时在执行：${results.map((r) => `${r.name}:${r.start}-${r.end}`).join(', ')}`).toBeLessThan(minEnd)
    } finally {
      for (const p of prepared) await p.ctx.close()
    }
  })
})
