import { createI18n } from '@zeokeel/i18n'
import { beforeAll, describe, expect, it } from 'vitest'
import { notificationText } from './notificationText.ts'

let t: Parameters<typeof notificationText>[0]
beforeAll(async () => {
  const i18n = await createI18n('zh-CN')
  t = i18n.t.bind(i18n) as unknown as typeof t
})

describe('notificationText：通知的展示层兜底（ADR-132）', () => {
  it('旧格式：标题中的内部任务名换成业务名，正文的 SQL 原文换成业务说明', () => {
    const v = notificationText(t, {
      title: '后台任务失败：system.task',
      body: 'asset@test: ERROR: column t.kind does not exist (SQLSTATE 42703)',
    })
    expect(v.title).toBe('后台任务执行失败：系统定时维护')
    expect(v.body).toBe('应用 asset（测试版）的后台任务没有完成，详细原因已记录。平台管理员可在「审计与任务」中查看。')
  })

  it('正式版应用前缀', () => {
    const v = notificationText(t, {
      title: '后台任务失败：data.import',
      body: 'crm: ERROR: duplicate key (SQLSTATE 23505)',
    })
    expect(v.title).toBe('后台任务执行失败：导入数据')
    expect(v.body).toContain('应用 crm 的后台任务没有完成')
  })

  it('知道应用名称时，旧格式正文写应用名而不是应用标识（ADR-140）', () => {
    const v = notificationText(
      t,
      { title: '后台任务失败：system.task', body: 'asset@test: ERROR: column t.kind does not exist (SQLSTATE 42703)' },
      (key) => (key === 'asset' ? '固定资产' : undefined),
    )
    expect(v.body).toBe(
      '应用「固定资产」（测试版）的后台任务没有完成，详细原因已记录。平台管理员可在「审计与任务」中查看。',
    )
  })

  it('没有登记的任务类型显示 "系统维护任务"，不显示原值', () => {
    expect(notificationText(t, { title: '后台任务失败：foo.bar_baz', body: null }).title).toBe(
      '后台任务执行失败：系统维护任务',
    )
  })

  it('其他通知里出现 SQLSTATE / 堆栈等技术信息时整体换成通用说明', () => {
    const v = notificationText(t, { title: '导出失败', body: 'pq: relation "x" does not exist (SQLSTATE 42P01)' })
    expect(v.title).toBe('导出失败')
    expect(v.body).toBe('系统处理时出现问题，详细原因已记录。如需帮助请联系平台管理员。')
    expect(notificationText(t, { title: 'x', body: 'panic: runtime error\ngoroutine 1 [running]' }).body).not.toContain(
      'goroutine',
    )
  })

  it('新格式与普通通知原样显示', () => {
    const n = {
      title: '后台任务执行失败：系统定时维护',
      body: '应用 asset（测试版）的「系统定时维护」未能完成。详细原因已记录，任务编号 0a1b2c3d。可在「审计与任务」中查看详情。',
    }
    expect(notificationText(t, n)).toEqual(n)
    expect(notificationText(t, { title: '张三 在评论中提到了你', body: '请看一下 ERROR 列的数据' })).toEqual({
      title: '张三 在评论中提到了你',
      body: '请看一下 ERROR 列的数据',
    })
  })
})
