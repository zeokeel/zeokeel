import type { DraftPlanOutput } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { canPublish, editorErrors } from './DslPage.tsx'

const base: DraftPlanOutput = { risk: 'low', text: '', executable: true, changes: [], plan: null, contentHash: 'h' }

describe('canPublish（发布前的计划检查）', () => {
  it('可执行且无阻止项时可以发布', () => {
    expect(canPublish(base)).toBe(true)
    expect(canPublish({ ...base, executable: false })).toBe(false)
    expect(canPublish({ ...base, plan: { app: 'a', risk: 'low', steps: [], notes: null, blocked: ['x'] } })).toBe(false)
  })
})

describe('editorErrors（诊断 → 编辑器标记）', () => {
  it('保留行列与消息；带资源名的消息加前缀', () => {
    const d = { severity: 'error' as const, step: 2, code: 'c', doc: 0, path: '/spec', message: 'm' }
    expect(editorErrors([{ ...d, line: 3, column: 5 }])).toEqual([{ line: 3, column: 5, message: 'm' }])
    expect(editorErrors([{ ...d, kind: 'Object', name: 'a' }])).toEqual([{ message: 'Object/a: m' }])
  })
})
