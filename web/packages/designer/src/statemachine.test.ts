import { describe, expect, it } from 'vitest'
import { editResource, listResources } from './source.ts'
import {
  addState,
  addTransition,
  enableStateMachine,
  removeState,
  removeTransition,
  smGraph,
  smStates,
  unreachableStates,
  updateTransition,
} from './statemachine.ts'

const OBJ = `kind: Object
metadata: {name: opportunity, title: 商机}
spec:
  titleField: name
  schema:
    properties:
      name: {type: string, title: 名称}
      stage:
        type: string
        title: 阶段
        oneOf:
          - {const: lead, title: 线索}
          - {const: quoting, title: 报价}
          - {const: won, title: 赢单}
          - {const: lost, title: 输单}
          - {const: orphan, title: 孤立}
  stateMachine:
    field: stage
    initial: lead
    transitions:
      - name: quote   # 报价
        title: 报价
        from: [lead]
        to: quoting
        guard: "self.name != ''"
        guardMessage: 需要名称
      - {name: win, title: 赢单, from: [quoting], to: won}
      - {name: lose, title: 输单, from: ["*"], to: lost}
`

const obj = (src = OBJ) => listResources(src)[0]?.value as never
const edit = (fn: Parameters<typeof editResource>[2], src = OBJ) => editResource(src, 0, fn)

describe('状态机图（第 5.5.7 节）', () => {
  it('状态来自状态字段的枚举选项', () => {
    expect(smStates(obj())).toEqual([
      { value: 'lead', title: '线索' },
      { value: 'quoting', title: '报价' },
      { value: 'won', title: '赢单' },
      { value: 'lost', title: '输单' },
      { value: 'orphan', title: '孤立' },
    ])
  })

  it('节点 = 状态（标记初始状态与不可达状态），边 = 流转；"*" 展开为除 to 以外的全部状态', () => {
    const g = smGraph(obj())
    expect(g.nodes.map((n) => [n.id, n.initial, n.unreachable])).toEqual([
      ['lead', true, false],
      ['quoting', false, false],
      ['won', false, false],
      ['lost', false, false],
      ['orphan', false, true],
    ])
    expect(g.edges.filter((e) => e.transition === 0)).toEqual([
      {
        id: 't0:lead',
        source: 'lead',
        target: 'quoting',
        transition: 0,
        label: '报价',
        wildcard: false,
        guarded: true,
      },
    ])
    const lose = g.edges.filter((e) => e.transition === 2)
    expect(lose.map((e) => e.source)).toEqual(['lead', 'quoting', 'won', 'orphan'])
    expect(lose.every((e) => e.wildcard)).toBe(true)
  })

  it('unreachableStates：从 initial 不可达的状态（校验第 7 步只警告）', () => {
    expect(unreachableStates(obj())).toEqual(['orphan'])
  })

  it('没有状态机时图为空', () => {
    expect(smGraph(listResources('kind: Object\nmetadata: {name: a}\nspec: {}\n')[0]?.value as never)).toEqual({
      nodes: [],
      edges: [],
    })
  })
})

describe('状态机编辑', () => {
  it('addTransition 连线生成流转：名称不冲突、不使用保留名、title 取目标状态显示名', () => {
    const out = edit((d) => addTransition(d, 'won', 'lost'))
    const t = (obj(out) as { spec: { stateMachine: { transitions: Record<string, unknown>[] } } }).spec.stateMachine
      .transitions[3]
    expect(t).toEqual({ name: 'to_lost', title: '输单', from: ['won'], to: 'lost' })
    const out2 = edit((d) => addTransition(d, 'won', 'lost'), out)
    const t2 = (obj(out2) as { spec: { stateMachine: { transitions: { name: string }[] } } }).spec.stateMachine
      .transitions[4]
    expect(t2?.name).toBe('to_lost_2')
  })

  it('updateTransition 修改守卫、requiredFields、审批；空值删除键；保留注释', () => {
    const out = edit((d) =>
      updateTransition(d, 0, {
        guard: '',
        guardMessage: undefined,
        requiredFields: ['name'],
        approval: { name: 'big_deal', when: 'self.x > 1.0' },
        roles: [],
      }),
    )
    const t = (obj(out) as { spec: { stateMachine: { transitions: Record<string, unknown>[] } } }).spec.stateMachine
      .transitions[0]
    expect(t).toEqual({
      name: 'quote',
      title: '报价',
      from: ['lead'],
      to: 'quoting',
      requiredFields: ['name'],
      approval: { name: 'big_deal', when: 'self.x > 1.0' },
    })
    expect(out).toContain('# 报价')
  })

  it('updateTransition 改名校验保留名与重名', () => {
    expect(() => edit((d) => updateTransition(d, 0, { name: 'delete' }))).toThrow()
    expect(() => edit((d) => updateTransition(d, 0, { name: 'win' }))).toThrow()
  })

  it('removeTransition 删除流转', () => {
    const out = edit((d) => removeTransition(d, 1))
    expect(
      (obj(out) as { spec: { stateMachine: { transitions: { name: string }[] } } }).spec.stateMachine.transitions.map(
        (t) => t.name,
      ),
    ).toEqual(['quote', 'lose'])
  })

  it('addState / removeState 修改状态字段的选项；删除状态时一并删除指向它的流转并从 from 中移除', () => {
    const out = edit((d) => addState(d, 'negotiating', '谈判'))
    expect(smStates(obj(out)).map((s) => s.value)).toContain('negotiating')
    const out2 = edit((d) => removeState(d, 'quoting'))
    const v = obj(out2) as { spec: { stateMachine: { transitions: { name: string; from: string[] }[] } } }
    expect(smStates(v as never).map((s) => s.value)).toEqual(['lead', 'won', 'lost', 'orphan'])
    // quote（to quoting）被删除；win 的 from 只有 quoting，变空后删除
    expect(v.spec.stateMachine.transitions.map((t) => t.name)).toEqual(['lose'])
    expect(() => edit((d) => removeState(d, 'lead'))).toThrow()
  })

  it('enableStateMachine 选择 enum 字段并以第一个选项为初始状态', () => {
    const src = `kind: Object
metadata: {name: a, title: A}
spec:
  titleField: s
  schema:
    properties:
      s: {type: string, title: S, oneOf: [{const: x, title: X}, {const: y, title: Y}]}
      n: {type: integer, title: N}
`
    const out = editResource(src, 0, (d) => enableStateMachine(d, 's'))
    expect(((listResources(out)[0]?.value ?? {}) as { spec: { stateMachine: unknown } }).spec.stateMachine).toEqual({
      field: 's',
      initial: 'x',
      transitions: [],
    })
    expect(() => editResource(src, 0, (d) => enableStateMachine(d, 'n'))).toThrow()
  })
})
