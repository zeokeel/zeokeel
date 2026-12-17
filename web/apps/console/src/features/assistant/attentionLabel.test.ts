import { describe, expect, it } from 'vitest'
import { attentionLabel } from './attentionLabel.ts'
import type { ChatEntry } from './personalAssistant.ts'

const t = ((k: string, o?: Record<string, unknown>) => (o ? `${k}|${JSON.stringify(o)}` : k)) as never

// 右侧"需要你处理"的标题：需要连接 / 重新授权的问题显示"需要连接钉钉"，而不是笼统的"助理需要你的回答"（r7 走查）。
describe('attentionLabel', () => {
  it('需要连接 / 授权过期', () => {
    const connect = {
      kind: 'question',
      questions: [{ id: 'q', kind: 'connector_connect', connector: 'dingtalk', connectorTitle: '钉钉', question: '' }],
    } as unknown as ChatEntry
    expect(attentionLabel(t, connect)).toBe('connectors.thread.connectTitle|{"title":"钉钉"}')
    const reauth = {
      kind: 'question',
      questions: [{ id: 'q', kind: 'connector_reauth', connector: 'lark', connectorTitle: '飞书', question: '' }],
    } as unknown as ChatEntry
    expect(attentionLabel(t, reauth)).toBe('connectors.thread.reauthTitle|{"title":"飞书"}')
  })

  it('普通提问与命令审批不变', () => {
    expect(
      attentionLabel(t, { kind: 'question', questions: [{ id: 'q', kind: 'single' }] } as unknown as ChatEntry),
    ).toBe('personalAssistant.answer.title')
    expect(
      attentionLabel(t, {
        kind: 'question',
        questions: [{ id: 'q', kind: 'command_approval' }],
      } as unknown as ChatEntry),
    ).toBe('assistantWorkbench.command.title')
  })
})
