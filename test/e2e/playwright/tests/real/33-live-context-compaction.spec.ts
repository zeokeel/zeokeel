// 真实模型长任务上下文管理（本地/手动）：小上下文窗口（16k）下读一个 200KB+ 的日志文件（需多段读取），
// 通过浏览器上传并提问首尾两处信息；界面得到正确答案后，再从数据库核对任务事件里出现过 context_compacted
// （界面上没有该事件的展示；它验证“自动压缩上下文”真的发生了，而不是只看助理自述）。
import { execFileSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { liveEnabled, liveUser, loginViaUI, newConversation, sendMessage, waitTask } from '../../support/live.ts'
import { expect, realTest as test } from '../../support/real.ts'

const dsn = process.env.ZEOKEEL_LIVE_PG_DSN ?? ''
const statePath = process.env.ZEOKEEL_LIVE_STATE ?? ''

function psql(sql: string): string {
  return execFileSync('psql', [dsn, '-Atc', sql], { encoding: 'utf8' }).trim()
}

test.describe('真实模型长任务上下文', () => {
  test('读长文件触发自动压缩上下文并答对首尾信息 @real', async ({ page, baseURL }) => {
    test.skip(!liveEnabled, '需要 ZEOKEEL_E2E_LIVE_MODEL=1')
    test.skip(process.env.ZEOKEEL_LIVE_COMPACTION !== '1', '需要 ZEOKEEL_LIVE_COMPACTION=1（小上下文窗口实例）')
    test.skip(!dsn || !statePath, '需要 ZEOKEEL_LIVE_PG_DSN 与 ZEOKEEL_LIVE_STATE')
    const user = liveUser('ctx')
    test.skip(!user, '缺少测试账号 ctx（.env）')
    if (!user) return
    test.setTimeout(900_000)
    void baseURL

    const state = JSON.parse(readFileSync(statePath, 'utf8')) as { users: Record<string, { id: string }> }
    const userId = state.users.ctx?.id
    expect(userId, 'state 中缺少 ctx 用户 ID').toBeTruthy()
    if (!userId) return
    const countCompactions = () =>
      Number(
        psql(
          `SELECT count(*) FROM platform.agent_task_event e JOIN platform.agent_task t ON t.id = e.task_id
           WHERE t.user_id = '${userId}' AND e.type = 'context_compacted'`,
        ),
      )
    const before = countCompactions()

    const lines = ['项目代号：蓝鲸七号']
    for (let i = 0; i < 3200; i++) {
      lines.push(`第 ${i} 条记录：${'日常巡检数据'.repeat(8)}，状态正常。`)
    }
    lines.push('验收口令：青松-73')
    const name = `大日志-${Date.now().toString(36)}.txt`

    await loginViaUI(page, user)
    await newConversation(page)
    await page.locator('[data-zk="assistant-upload-input"]').setInputFiles({
      name,
      mimeType: 'text/plain',
      buffer: Buffer.from(lines.join('\n'), 'utf8'),
    })
    await expect(
      page.locator('[data-zk="assistant-attachment"][data-status="done"]').filter({ hasText: name }),
    ).toBeVisible({ timeout: 60_000 })

    await sendMessage(
      page,
      '请读取上传的日志文件（很长，请分段全部读完再回答）：第一行的项目代号是什么？最后一行的验收口令是什么？只回答这两个值，不要提问。',
    )
    // 模型可能先输出一句 “第一行已读到…” 再继续调用工具；waitTask 可能看到中间文字就返回，
    // 这里反复等到最终回复同时包含首尾两个值（仍全部通过界面状态判断，不调内部接口）。
    let reply = ''
    const deadline = Date.now() + 780_000
    while (Date.now() < deadline) {
      reply = await waitTask(page, '长日志上下文压缩', 780_000)
      if (reply.includes('蓝鲸七号') && reply.includes('青松-73')) break
      await page.waitForTimeout(1000)
    }
    expect(reply, reply).toContain('蓝鲸七号')
    expect(reply, reply).toContain('青松-73')

    // 压缩事件在任务完成前写入；刚结束的瞬间也允许短暂同步延迟。
    await expect.poll(() => countCompactions(), { timeout: 30_000 }).toBeGreaterThan(before)
  })
})
