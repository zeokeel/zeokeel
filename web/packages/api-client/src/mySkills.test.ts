import { describe, expect, it } from 'vitest'
import type { createApiClient } from './client.ts'
import {
  deleteMySkill,
  draftSkill,
  emptySkillForm,
  filterMySkills,
  formFromDetail,
  formFromDraft,
  getMySkill,
  listMySkills,
  type MySkillDetail,
  type MySkillItem,
  promoteSkill,
  type SkillDraft,
  saveMySkill,
  setMySkillStatus,
  shareMySkill,
  shouldSuggestSkill,
  skillFormProblems,
  skillFormToInput,
  skillOverview,
} from './mySkills.ts'

function fakeClient(handlers: Record<string, (args?: Record<string, unknown>) => unknown>) {
  const calls: { cap: string; args: Record<string, unknown> | undefined }[] = []
  const client = {
    async call(cap: string, args?: Record<string, unknown>) {
      calls.push({ cap, args })
      const h = handlers[cap]
      if (!h) throw new Error(`unexpected ${cap}`)
      return h(args)
    },
  }
  return { client: client as unknown as ReturnType<typeof createApiClient>, calls }
}

const item = (o: Partial<MySkillItem>): MySkillItem => ({
  id: 'a',
  name: 'personal-0123456789ab',
  title: 't',
  when: 'w',
  source: 'mine',
  scopeLevel: 'personal',
  ownerDeptId: null,
  status: 'enabled',
  shareRequested: false,
  fileCount: 0,
  noteCount: 0,
  stepCount: 0,
  lastSuccessAt: null,
  stale: false,
  createdAt: '2026-12-01T00:00:00Z',
  updatedAt: '2026-12-01T00:00:00Z',
  ...o,
})

describe('我的技能 api（ADR-335～338）', () => {
  it('各能力与参数', async () => {
    const detail = { ...item({}), instructions: '', steps: [], inputs: [], outputs: [], files: [], notes: [] }
    const { client, calls } = fakeClient({
      'platform.skill.mine.list': () => ({ items: [], mineCount: 0, mineLimit: 100 }),
      'platform.skill.mine.get': () => detail,
      'platform.skill.mine.save': () => detail,
      'platform.skill.mine.set_status': () => detail,
      'platform.skill.mine.delete': () => ({ id: 'a', deleted: true }),
      'platform.skill.mine.share': () => detail,
      'platform.skill.mine.draft': () => ({ title: 'x', when: 'y', steps: [], generated: 'basic' }),
      'platform.skill.personal.overview': () => ({ total: 1, owners: 1, shareRequests: [] }),
      'platform.skill.promote': () => ({ id: 'o' }),
    })
    await listMySkills(client)
    await getMySkill(client, 'a')
    await saveMySkill(client, { title: 't', when: 'w' })
    await setMySkillStatus(client, 'a', 'trial')
    await deleteMySkill(client, 'a')
    await shareMySkill(client, 'a', true)
    await draftSkill(client, { conversationIds: ['c1'] })
    await skillOverview(client)
    await promoteSkill(client, 'a', 'org-x')
    expect(calls.map((c) => c.cap)).toEqual([
      'platform.skill.mine.list',
      'platform.skill.mine.get',
      'platform.skill.mine.save',
      'platform.skill.mine.set_status',
      'platform.skill.mine.delete',
      'platform.skill.mine.share',
      'platform.skill.mine.draft',
      'platform.skill.personal.overview',
      'platform.skill.promote',
    ])
    expect(calls[3]?.args).toEqual({ id: 'a', status: 'trial' })
    expect(calls[5]?.args).toEqual({ id: 'a', cancel: true })
    expect(calls[8]?.args).toEqual({ id: 'a', name: 'org-x' })
  })

  it('筛选：全部 / 我创建的 / 团队分发', () => {
    const items = [item({ id: '1' }), item({ id: '2', source: 'team' })]
    expect(filterMySkills(items, 'all').map((i) => i.id)).toEqual(['1', '2'])
    expect(filterMySkills(items, 'mine').map((i) => i.id)).toEqual(['1'])
    expect(filterMySkills(items, 'team').map((i) => i.id)).toEqual(['2'])
  })

  it('表单：空表单、详情 → 表单、草稿 → 表单、提交输入', () => {
    expect(emptySkillForm()).toEqual({
      title: '',
      description: '',
      when: '',
      instructions: '',
      status: 'enabled',
      steps: [],
      inputs: [],
      outputs: [],
      files: [],
      notes: [],
    })
    const d: MySkillDetail = {
      ...item({ status: 'trial', description: 'd' }),
      instructions: 'i',
      steps: [{ title: 's', gate: 'confirm' }],
      inputs: [{ name: 'n', required: true }],
      outputs: [{ kind: 'file', description: 'o' }],
      files: [{ name: 'a.py', content: 'x' }],
      notes: [{ text: 'n', verified: '2026-11' }],
    }
    const f = formFromDetail(d)
    expect(f.status).toBe('trial')
    expect(f.steps[0]).toEqual({ title: 's', detail: '', gate: 'confirm' })
    const draft: SkillDraft = {
      title: 'x',
      when: 'y',
      instructions: '',
      steps: [{ title: 'a', gate: 'auto' }],
      inputs: [],
      outputs: [],
      files: [],
      generated: 'model',
      sourceConversationIds: ['c1'],
      sourceTaskIds: [],
    }
    const df = formFromDraft(draft)
    expect(df.title).toBe('x')
    expect(df.status).toBe('enabled')
    // 提交：去首尾空白、丢弃空步骤 / 空输入 / 空产出、带上来源
    const input = skillFormToInput(
      {
        ...df,
        title: ' x ',
        steps: [
          { title: ' a ', detail: '', gate: 'auto' },
          { title: ' ', detail: '', gate: 'auto' },
        ],
        inputs: [{ name: '', description: '', required: false }],
        outputs: [{ kind: 'file', description: ' ' }],
      },
      { id: 'k', sourceConversationIds: ['c1'] },
    )
    expect(input).toEqual({
      id: 'k',
      title: 'x',
      description: '',
      when: 'y',
      instructions: '',
      status: 'enabled',
      steps: [{ title: 'a', gate: 'auto' }],
      inputs: [],
      outputs: [],
      files: [],
      notes: [],
      sourceConversationIds: ['c1'],
    })
  })

  it('表单校验：名称、何时使用、步骤或指引至少一项、附件名', () => {
    const f = { ...emptySkillForm() }
    expect(skillFormProblems(f)).toEqual({ title: 'required', when: 'required', instructions: 'required' })
    expect(
      skillFormProblems({
        ...f,
        title: 'a',
        when: 'b',
        steps: [{ title: 's', detail: '', gate: 'auto' }],
        files: [
          { name: 'a/b', content: '' },
          { name: 'x', content: '' },
          { name: 'x', content: '' },
        ],
      }),
    ).toEqual({ files: 'invalid' })
    expect(skillFormProblems({ ...f, title: 'a'.repeat(61), when: 'b', instructions: 'c' })).toEqual({
      title: 'tooLong',
    })
  })

  it('完成多步任务后的轻提示：≥3 步、有写操作、任务完成、未关闭提示、没用过技能', () => {
    const base = { done: true, dismissed: false, usedSkill: false, hadWrite: true }
    expect(shouldSuggestSkill({ ...base, steps: 3 })).toBe(true)
    expect(shouldSuggestSkill({ ...base, steps: 2 })).toBe(false)
    expect(shouldSuggestSkill({ ...base, steps: 5, done: false })).toBe(false)
    expect(shouldSuggestSkill({ ...base, steps: 5, dismissed: true })).toBe(false)
    expect(shouldSuggestSkill({ ...base, steps: 5, usedSkill: true })).toBe(false)
  })

  it('U9：只查资料的简单问答（没有写操作）不提示存为技能', () => {
    expect(shouldSuggestSkill({ steps: 6, done: true, dismissed: false, usedSkill: false, hadWrite: false })).toBe(
      false,
    )
  })
})
