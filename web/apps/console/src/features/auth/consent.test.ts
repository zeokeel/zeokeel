import { describe, expect, it } from 'vitest'
import { consentDecideArgs } from './ConsentPage.tsx'

// platform.consent.decide 的输入 {id, decision: approve|reject}（后端 internal/platform/consent.go 的 inputSchema）
describe('consentDecideArgs（platform.consent.decide 的输入）', () => {
  it('同意 → decision = approve', () => {
    expect(consentDecideArgs('c1', true)).toEqual({ id: 'c1', decision: 'approve' })
  })
  it('拒绝 → decision = reject', () => {
    expect(consentDecideArgs('c1', false)).toEqual({ id: 'c1', decision: 'reject' })
  })
})
