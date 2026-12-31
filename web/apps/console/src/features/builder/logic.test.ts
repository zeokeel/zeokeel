import { describe, expect, it } from 'vitest'
import {
  askTarget,
  autoAppKey,
  autoAppName,
  copyCandidates,
  draftChangeItems,
  FOCUS_KINDS,
  filterTemplates,
  firstMessage,
  focusPath,
  focusSelection,
  generateStart,
  nextSuggestions,
  objectTitles,
  shownShots,
  stepsSubstepDone,
  templateDescription,
  templateIndustries,
  testEnvLoaded,
  versionChanges,
  wizardStep,
} from './logic.ts'

describe('AI 优先创建：应用名称与标识自动生成（ADR-555）', () => {
  it('名称优先取模板标题，否则取需求描述的第一个短句；空描述回退默认名', () => {
    expect(autoAppName('客户关系管理', '客户关系管理', '未命名应用')).toBe('客户关系管理')
    expect(autoAppName('员工在线提交请假申请，部门经理审批', undefined, '未命名应用')).toBe('员工在线提交请假申请')
    expect(autoAppName('  第一行\n第二行', undefined, '未命名应用')).toBe('第一行')
    expect(autoAppName('   ', undefined, '未命名应用')).toBe('未命名应用')
    expect(autoAppName('长'.repeat(80), undefined, '未命名应用')).toHaveLength(24)
  })
  it('标识优先取模板名，不符合规则或已被占用时回退到 app + 5 位随机字符', () => {
    expect(autoAppKey('leave', new Set(), () => 0)).toBe('leave')
    expect(autoAppKey('leave', new Set(['leave']), () => 0)).toMatch(/^app[a-z0-9]{5}$/)
    expect(autoAppKey('账单', new Set(), () => 0)).toMatch(/^app[a-z0-9]{5}$/)
    expect(autoAppKey(undefined, new Set(), () => 0)).toMatch(/^app[a-z0-9]{5}$/)
  })
})

describe('wizardStep（第 14.6 节：向导当前步骤由状态推导，不另存）', () => {
  const app = { launchedAt: null }
  it('应用未创建 → ①', () => {
    expect(wizardStep({})).toBe(0)
  })
  it('未发布且无草稿、或草稿有错误 → ②', () => {
    expect(wizardStep({ app, draft: { exists: false, valid: false } })).toBe(1)
    expect(wizardStep({ app, draft: { exists: true, valid: false } })).toBe(1)
  })
  it('草稿有效 → ③；记住的步骤（个人偏好 wizard.<key>.step）优先，但不超过状态允许的步骤', () => {
    const draft = { exists: true, valid: true }
    expect(wizardStep({ app, draft, testenv: { status: 'syncing', inSync: false } })).toBe(2)
    expect(wizardStep({ app, draft, testenv: { status: 'syncing', inSync: false }, remembered: 3 })).toBe(3)
    // ⑤ 要求测试版 ready 且已同步当前草稿
    expect(wizardStep({ app, draft, testenv: { status: 'syncing', inSync: false }, remembered: 4 })).toBe(3)
    expect(wizardStep({ app, draft, testenv: { status: 'ready', inSync: true }, remembered: 4 })).toBe(4)
    // 记住的步骤早于状态时回到状态推导的最早步骤 ③
    expect(wizardStep({ app, draft, testenv: { status: 'ready', inSync: true }, remembered: 1 })).toBe(2)
  })
  it('选模板且无需修改：草稿已有效 → 可直接 ③', () => {
    expect(wizardStep({ app, draft: { exists: true, valid: true } })).toBe(2)
  })
  it('launchedAt 非空 → 向导已完成', () => {
    expect(wizardStep({ app: { launchedAt: '2026-12-01T00:00:00Z' } })).toBe('done')
  })
})

const obj = (name: string, props: Record<string, unknown>) => ({
  kind: 'Object',
  name,
  value: { spec: { schema: { properties: props } } },
})

describe('stepsSubstepDone（第 14.7 节 "下一步" 可用的条件）', () => {
  it('对象：≥ 1 个对象', () => {
    expect(stepsSubstepDone('objects', [])).toBe(false)
    expect(stepsSubstepDone('objects', [obj('a', {})])).toBe(true)
  })
  it('字段：每个对象 ≥ 1 个非系统字段', () => {
    expect(stepsSubstepDone('fields', [obj('a', { x: {} }), obj('b', {})])).toBe(false)
    expect(stepsSubstepDone('fields', [obj('a', { x: {} }), obj('b', { _id: {}, y: {} })])).toBe(true)
    expect(stepsSubstepDone('fields', [obj('b', { _owner: {} })])).toBe(false)
  })
  it('角色：≥ 1 个非 admin 角色；流程与页面无要求', () => {
    expect(stepsSubstepDone('roles', [{ kind: 'Role', name: 'admin', value: {} }])).toBe(false)
    expect(stepsSubstepDone('roles', [{ kind: 'Role', name: 'sales', value: {} }])).toBe(true)
    expect(stepsSubstepDone('flows', [])).toBe(true)
    expect(stepsSubstepDone('pages', [])).toBe(true)
  })
})

describe('nextSuggestions（第 12.11.3 节概览 "下一步建议"）', () => {
  it('按状态生成', () => {
    expect(nextSuggestions({ draftErrors: 3, launched: false })).toEqual([{ key: 'fix', count: 3 }])
    expect(
      nextSuggestions({
        draftErrors: 0,
        launched: false,
        testenv: { status: 'ready', inSync: true, records: {}, usage: { mutations7d: 0 } },
      }),
    ).toEqual([{ key: 'seed' }])
    expect(
      nextSuggestions({
        draftErrors: 0,
        launched: false,
        hasChanges: true,
        testenv: { status: 'ready', inSync: true, records: { a: 20 }, usage: { mutations7d: 4 } },
      }),
    ).toEqual([{ key: 'publish' }])
    expect(nextSuggestions({ draftErrors: 0, launched: true, prodMembers: 1 })).toEqual([{ key: 'invite' }])
    expect(nextSuggestions({ draftErrors: 0, launched: true, prodMembers: 3 })).toEqual([])
  })
  it('没有草稿变更时建议去构建', () => {
    expect(nextSuggestions({ draftErrors: 0, launched: false, hasChanges: false })).toEqual([{ key: 'build' }])
  })
})

describe('draftChangeItems（概览变更清单：草稿相对正式版，带 before / after 与显示名）', () => {
  it('由 draft.plan 的 changes 与两个版本的 sources 组装', () => {
    const r = (kind: string, name: string, id: string, title?: string) => ({
      kind,
      metadata: { name, id, ...(title ? { title } : {}) },
    })
    const items = draftChangeItems(
      [
        { change: 'modified', kind: 'Object', name: 'a', id: 'obj_a' },
        { change: 'added', kind: 'View', name: 'v', id: 'viw_v' },
        { change: 'removed', kind: 'Role', name: 'r', id: 'rol_r' },
      ],
      {
        content: { resources: [r('Object', 'a', 'obj_a', '甲'), r('View', 'v', 'viw_v', '视图')] },
        sources: { obj_a: 'A1', viw_v: 'V1' },
      },
      {
        content: { resources: [r('Object', 'a', 'obj_a'), r('Role', 'r', 'rol_r', '角色')] },
        sources: { obj_a: 'A0', rol_r: 'R0' },
      },
    )
    expect(items).toEqual([
      { id: 'obj_a', kind: 'Object', name: 'a', title: '甲', change: 'modified', before: 'A0', after: 'A1' },
      { id: 'viw_v', kind: 'View', name: 'v', title: '视图', change: 'added', after: 'V1' },
      { id: 'rol_r', kind: 'Role', name: 'r', title: '角色', change: 'removed', before: 'R0' },
    ])
  })
})

describe('focusSelection（数据模型 / 流程与审批 / 页面与导航 页默认选中的资源，第 12.2 节）', () => {
  const rs = [
    { kind: 'Application', name: 'crm', value: {} },
    { kind: 'Object', name: 'deal', value: { spec: { stateMachine: { field: 's' } } } },
    { kind: 'Object', name: 'lead', value: { spec: {} } },
    { kind: 'View', name: 'deal_list', value: {} },
    { kind: 'Workflow', name: 'on_won', value: {} },
    { kind: 'Approval', name: 'big_deal', value: {} },
  ]
  it('model：地址中的对象，否则第一个对象；没有对象时打开关系图', () => {
    expect(focusSelection(rs, 'model')).toBe('Object/deal')
    expect(focusSelection(rs, 'model', 'lead')).toBe('Object/lead')
    expect(focusSelection(rs, 'model', 'nope')).toBe('Object/deal')
    expect(focusSelection([], 'model')).toBe('relations')
  })
  it('flows：地址中的流程或审批，否则审批优先、其次自动化；都没有时不选中', () => {
    expect(focusSelection(rs, 'flows')).toBe('Approval/big_deal')
    expect(focusSelection(rs, 'flows', 'on_won')).toBe('Workflow/on_won')
    expect(
      focusSelection(
        rs.filter((r) => r.kind !== 'Approval'),
        'flows',
      ),
    ).toBe('Workflow/on_won')
    expect(focusSelection([], 'flows')).toBeUndefined()
  })
  it('pages：第一个视图、表单或导航；都没有时不选中', () => {
    expect(focusSelection(rs, 'pages')).toBe('View/deal_list')
    expect(focusSelection([], 'pages')).toBeUndefined()
  })
})

describe('FOCUS_KINDS 与 focusPath（各入口列出的资源与深链接地址）', () => {
  it('各入口只列出本页的资源', () => {
    expect(FOCUS_KINDS.model).toEqual(['Object'])
    expect(FOCUS_KINDS.flows).toEqual(['Workflow', 'Approval'])
    expect(FOCUS_KINDS.pages).toEqual(['View', 'Form', 'Navigation'])
  })
  it('数据模型 /model/:object、流程 /flows/:name；页面与导航没有深链接', () => {
    expect(focusPath('crm', 'model', 'Object/deal')).toBe('/studio/crm/model/deal')
    expect(focusPath('crm', 'model', 'relations')).toBe('/studio/crm/model')
    expect(focusPath('crm', 'flows', 'Approval/big_deal')).toBe('/studio/crm/flows/big_deal')
    expect(focusPath('a b', 'flows', 'Workflow/on_won')).toBe('/studio/a%20b/flows/on_won')
    expect(focusPath('crm', 'pages', 'View/deal_list')).toBeUndefined()
  })
})

describe('copyCandidates（"从测试版复制成员"：测试版绑定中正式版尚未有的行）', () => {
  const m = (subjectType: 'user' | 'group' | 'department', subjectId: string, displayName = subjectId) => ({
    subjectType,
    subjectId,
    displayName,
    includeSubDepartments: false,
    createdAt: '',
  })
  it('跳过正式版已有的绑定与正式版不存在的角色', () => {
    const rows = copyCandidates(
      [
        { role: { name: 'sales', title: '销售' }, members: [m('user', 'u1', '张三'), m('user', 'u2')] },
        { role: { name: 'gone', title: '已删除' }, members: [m('user', 'u3')] },
      ],
      [{ role: { name: 'sales', title: '销售' }, members: [m('user', 'u2')] }],
    )
    expect(rows).toEqual([
      {
        key: 'sales/user/u1',
        role: 'sales',
        roleTitle: '销售',
        subjectType: 'user',
        subjectId: 'u1',
        displayName: '张三',
        includeSubDepartments: false,
      },
    ])
  })
})

describe('filterTemplates（模板库：分类、搜索、行业）', () => {
  const tp = (name: string, category: string, extra: Record<string, unknown> = {}) => ({
    name,
    title: name,
    summary: '',
    category,
    ...extra,
  })
  const items = [
    tp('crm', 'sales', { title: '客户管理', industries: ['制造'], tags: ['线索'] }),
    tp('expense', 'finance', { summary: '差旅报销' }),
    tp('ticket', 'it', { industries: ['互联网'] }),
  ]
  it('分类、关键字（标题 / 摘要 / 标签 / 名称）与行业同时生效', () => {
    expect(filterTemplates(items, {}).map((x) => x.name)).toEqual(['crm', 'expense', 'ticket'])
    expect(filterTemplates(items, { category: 'finance' }).map((x) => x.name)).toEqual(['expense'])
    expect(filterTemplates(items, { q: '报销' }).map((x) => x.name)).toEqual(['expense'])
    expect(filterTemplates(items, { q: '线索' }).map((x) => x.name)).toEqual(['crm'])
    expect(filterTemplates(items, { industry: '互联网' }).map((x) => x.name)).toEqual(['ticket'])
  })
  it('templateIndustries：去重排序', () => {
    expect(templateIndustries(items)).toEqual(['互联网', '制造'].sort())
  })
})

describe('versionChanges（草稿相对正式版的资源级差异，前端按资源文本比较；草稿无效时 draft.plan 不可用）', () => {
  const r = (kind: string, name: string, id: string) => ({ kind, metadata: { name, id } })
  it('新增 / 修改 / 删除，按 kind、name 排序', () => {
    const draft = {
      content: { resources: [r('Object', 'a', 'o1'), r('View', 'v', 'v1')] },
      sources: { o1: 'A1', v1: 'V' },
    }
    const pub = {
      content: { resources: [r('Object', 'a', 'o1'), r('Role', 'x', 'r1'), r('Form', 'f', 'f1')] },
      sources: { o1: 'A0', r1: 'R', f1: 'F' },
    }
    expect(versionChanges(draft, pub)).toEqual([
      { change: 'removed', kind: 'Form', name: 'f', id: 'f1' },
      { change: 'modified', kind: 'Object', name: 'a', id: 'o1' },
      { change: 'removed', kind: 'Role', name: 'x', id: 'r1' },
      { change: 'added', kind: 'View', name: 'v', id: 'v1' },
    ])
    expect(versionChanges(pub, pub)).toEqual([])
  })
})

describe('objectTitles', () => {
  it('对象名 → 显示名', () => {
    const m = objectTitles({
      resources: [
        { kind: 'Object', metadata: { name: 'v', title: '访客' } },
        { kind: 'Role', metadata: { name: 'r', title: 'R' } },
      ],
    })
    expect([...m]).toEqual([['v', '访客']])
  })
})

describe('askTarget（"让 AI 修改这里" 的目标资源）', () => {
  const rs = [
    { kind: 'Object', name: 'deal', value: { metadata: { title: '商机' } } },
    { kind: 'Form', name: 'deal_default', value: { metadata: { title: '商机表单' }, spec: { object: 'deal' } } },
    {
      kind: 'View',
      name: 'deal_board',
      value: { metadata: { title: '看板' }, spec: { object: 'deal', type: 'kanban' } },
    },
    {
      kind: 'View',
      name: 'deal_table',
      value: { metadata: { title: '商机列表' }, spec: { object: 'deal', type: 'table' } },
    },
    { kind: 'Object', name: 'lead', value: { metadata: {} } },
  ]
  it('表单 → 该对象的 Form；列表 → 该对象的表格视图；都没有时指向对象本身', () => {
    expect(askTarget(rs, 'form', 'deal')).toEqual({ kind: 'Form', name: 'deal_default', title: '商机表单' })
    expect(askTarget(rs, 'list', 'deal')).toEqual({ kind: 'View', name: 'deal_table', title: '商机列表' })
    expect(askTarget(rs, 'form', 'lead')).toEqual({ kind: 'Object', name: 'lead' })
  })
  it('流程：状态机指向对象，审批 / 自动化指向自身', () => {
    expect(askTarget(rs, 'flow', 'deal', 'state')).toEqual({ kind: 'Object', name: 'deal', title: '商机' })
    expect(askTarget([], 'flow', 'big', 'Approval')).toEqual({ kind: 'Approval', name: 'big' })
  })
})

describe('shownShots（模板详情的截图轮播：加载失败的截图不显示，全部失败时不占位）', () => {
  const shots = [
    { file: 'a.png', caption: '列表' },
    { file: 'b.png', caption: '看板' },
  ]
  it('去掉加载失败的截图，保持顺序', () => {
    expect(shownShots(shots, new Set(['a.png']))).toEqual([{ file: 'b.png', caption: '看板' }])
    expect(shownShots(shots, new Set())).toEqual(shots)
  })
  it('没有截图位或全部失败时为空', () => {
    expect(shownShots(undefined, new Set())).toEqual([])
    expect(shownShots(shots, new Set(['a.png', 'b.png']))).toEqual([])
  })
})

describe('向导模板芯片预填需求描述（第 14.6 节第 ① 步）', () => {
  it('描述为空或仍是上一个模板的自动文本时覆盖；用户自己写的不覆盖', () => {
    expect(templateDescription('', undefined, '基于客户关系管理：客户、联系人')).toBe('基于客户关系管理：客户、联系人')
    expect(templateDescription('  ', undefined, '基于A：x')).toBe('基于A：x')
    expect(templateDescription('基于A：x', '基于A：x', '基于B：y')).toBe('基于B：y')
    expect(templateDescription('基于A：x\n', '基于A：x', '基于B：y')).toBe('基于B：y')
    expect(templateDescription('我要管理客户', undefined, '基于A：x')).toBeUndefined()
    expect(templateDescription('基于A：x，另外加个合同', '基于A：x', '基于B：y')).toBeUndefined()
  })
  it('取消选择时清除自动文本，保留用户文字', () => {
    expect(templateDescription('基于A：x', '基于A：x', undefined)).toBe('')
    expect(templateDescription('我的需求', '基于A：x', undefined)).toBeUndefined()
    expect(templateDescription('', undefined, undefined)).toBeUndefined()
  })
})

describe('firstMessage（第 14.6 节第 ② 步首轮消息）', () => {
  it('无模板时为描述本身；有模板时加 "基于模板 <名> 调整："', () => {
    expect(firstMessage('做个报销系统')).toBe('做个报销系统')
    expect(firstMessage('加个合同对象', 'CRM')).toBe('基于模板 CRM 调整：加个合同对象')
  })
  it('描述以模板自动文本开头时不重复模板前缀', () => {
    const auto = '基于客户关系管理：客户、联系人'
    expect(firstMessage(auto, '客户关系管理', auto)).toBe(auto)
    expect(firstMessage(`${auto}\n再加一个合同审批`, '客户关系管理', auto)).toBe(
      '基于模板 客户关系管理 调整：再加一个合同审批',
    )
  })
})

describe('testEnvLoaded（测试版能力分区已加载，第 6.20.3 节；与 cmd/zeokeel testEnvApps 一致）', () => {
  it('ready / syncing / blocked：测试版能力（如 role.list）可调用', () => {
    for (const s of ['ready', 'syncing', 'blocked'] as const) expect(testEnvLoaded(s)).toBe(true)
  })
  it('none / provisioning / failed / deleting / 未知：不调用测试版能力（否则 "能力不存在"）', () => {
    for (const s of ['none', 'provisioning', 'failed', 'deleting', undefined] as const)
      expect(testEnvLoaded(s)).toBe(false)
  })
})

describe('copyCandidates：按部门授予的绑定（ADR-071）', () => {
  it('同一人不同部门分别比较，复制时带上部门', async () => {
    const { copyCandidates } = await import('./logic.ts')
    const m = (dept: string) => ({
      subjectType: 'user' as const,
      subjectId: 'u1',
      displayName: '张三',
      includeSubDepartments: false,
      scopeDepartmentId: dept,
      scopeIncludeChildren: true,
    })
    const rows = copyCandidates(
      [{ role: { name: 'mgr', title: '部门经理' }, members: [m('d1'), m('d2')] }],
      [{ role: { name: 'mgr', title: '部门经理' }, members: [m('d1')] }],
    )
    expect(rows.map((r) => [r.key, r.scopeDepartmentId, r.scopeIncludeChildren])).toEqual([
      ['mgr/user/u1/d2', 'd2', true],
    ])
  })
})

describe('generateStart（向导 ②：首轮消息只发一次，回到向导时打开已有会话）', () => {
  const base = {
    status: 'ready',
    empty: true,
    historyLoaded: true,
    conversations: [],
    description: '做个请假系统',
    sent: false,
  }
  it('会话历史加载前等待', () => {
    expect(generateStart({ ...base, historyLoaded: false })).toEqual({ kind: 'wait' })
    expect(generateStart({ ...base, status: 'loading' })).toEqual({ kind: 'wait' })
  })
  it('已有会话（新标签页、重新登录、从工作台回到向导）：打开最近的会话，不重发需求', () => {
    expect(generateStart({ ...base, conversations: [{ id: 'c2' }, { id: 'c1' }] })).toEqual({ kind: 'open', id: 'c2' })
    expect(generateStart({ ...base, conversations: [{ id: 'c2' }], sent: true })).toEqual({ kind: 'open', id: 'c2' })
  })
  it('没有会话且本标签页未发过：发出首轮消息', () => {
    expect(generateStart(base)).toEqual({ kind: 'send' })
  })
  it('已在对话中、没有描述或本标签页已发过：什么都不做', () => {
    expect(generateStart({ ...base, empty: false })).toEqual({ kind: 'none' })
    expect(generateStart({ ...base, description: '' })).toEqual({ kind: 'none' })
    expect(generateStart({ ...base, sent: true })).toEqual({ kind: 'none' })
  })
})
