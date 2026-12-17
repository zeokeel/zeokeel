import type { AppItemV2, AssistantFileItem, GlobalSearchHit, SlashSkill } from '@zeokeel/api-client'
import { describe, expect, it } from 'vitest'
import { applyRefPick, buildRefOptions, pickerKey, type RefOption, SLASH_COMMANDS } from './composerRefs.ts'

const apps = [
  { key: 'crm', name: '客户关系管理', branding: {} },
  { key: 'hr', name: '人事', branding: {} },
] as unknown as AppItemV2[]
const skills: SlashSkill[] = [{ name: 'weekly_report', title: '写周报' }]
const hits = [
  {
    app: 'crm',
    appTitle: '客户关系管理',
    object: 'customer',
    objectTitle: '客户',
    id: 'r1',
    title: '张三',
    snippet: '',
    score: 1,
  },
] as GlobalSearchHit[]
const files = [
  {
    path: 'uploads/合同.docx',
    name: '合同.docx',
    bytes: 1,
    mime: '',
    modifiedAt: '',
    previewable: true,
    source: 'workspace',
  },
  {
    path: 'reports/周报.md',
    name: '周报.md',
    bytes: 1,
    mime: '',
    modifiedAt: '',
    previewable: true,
    source: 'workspace',
  },
] as AssistantFileItem[]
const t = (k: string) => k

describe('输入框引用弹层（ADR-346）', () => {
  it('/：常用指令 + 技能，按关键词过滤', () => {
    const all = buildRefOptions({ char: '/', at: 0, query: '' }, { apps, skills, hits, files, t })
    expect(all.filter((o) => o.group === 'command')).toHaveLength(SLASH_COMMANDS.length)
    expect(all.find((o) => o.group === 'skill')?.ref).toEqual({ type: 'skill', name: 'weekly_report', label: '写周报' })
    const f = buildRefOptions({ char: '/', at: 0, query: '周报' }, { apps, skills, hits, files, t })
    expect(f.map((o) => o.group)).toEqual(['skill'])
  })

  it('@：应用在前（本地过滤），记录在后', () => {
    const opts = buildRefOptions({ char: '@', at: 0, query: '客户' }, { apps, skills, hits, files, t })
    expect(opts.map((o) => o.key)).toEqual(['app:crm', 'record:crm:customer:r1'])
    expect(opts[1]?.ref).toEqual({
      type: 'record',
      app: 'crm',
      object: 'customer',
      id: 'r1',
      label: '张三',
      hint: '客户关系管理 · 客户',
    })
  })

  it('#：工作区文件按名称过滤', () => {
    const opts = buildRefOptions({ char: '#', at: 0, query: '合同' }, { apps, skills, hits, files, t })
    expect(opts.map((o) => o.ref)).toEqual([{ type: 'file', path: 'uploads/合同.docx', label: '合同.docx' }])
  })

  it('键盘：上下循环、回车 / Tab 选中、Esc 关闭；没有选项时回车不拦截', () => {
    expect(pickerKey('ArrowDown', 0, 3)).toEqual({ action: 'move', index: 1 })
    expect(pickerKey('ArrowDown', 2, 3)).toEqual({ action: 'move', index: 0 })
    expect(pickerKey('ArrowUp', 0, 3)).toEqual({ action: 'move', index: 2 })
    expect(pickerKey('Enter', 1, 3)).toEqual({ action: 'pick' })
    expect(pickerKey('Tab', 1, 3)).toEqual({ action: 'pick' })
    expect(pickerKey('Escape', 1, 3)).toEqual({ action: 'close' })
    expect(pickerKey('Enter', 0, 0)).toBeUndefined()
    expect(pickerKey('a', 0, 3)).toBeUndefined()
  })

  it('选中后去掉触发字符与查询文字；指令插入文字模板', () => {
    const rec = buildRefOptions({ char: '@', at: 3, query: '张' }, { apps, skills, hits, files, t }).find(
      (o) => o.group === 'record',
    )
    expect(applyRefPick('帮我看@张 的情况', { char: '@', at: 3, query: '张' }, rec as NonNullable<typeof rec>)).toEqual(
      {
        text: '帮我看 的情况',
        caret: 3,
      },
    )
    const cmd = buildRefOptions({ char: '/', at: 0, query: '' }, { apps, skills, hits, files, t })[0] as RefOption
    const out = applyRefPick('/', { char: '/', at: 0, query: '' }, cmd)
    expect(out.text).toBe(cmd.insert)
    expect(out.caret).toBe(cmd.insert?.length)
  })
})
