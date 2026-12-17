// biome-ignore-all lint/suspicious/noThenProperty: Open Workflow 的流程指令键名就是 then
// biome-ignore-all lint/suspicious/noTemplateCurlyInString: Open Workflow 运行时表达式 ${ … }，不是模板字符串
import { describe, expect, it } from 'vitest'
import { editResource, listResources } from './source.ts'
import {
  addSwitchCase,
  addTask,
  connectTasks,
  flowGraph,
  moveTask,
  newWorkflow,
  removeTask,
  renameTask,
  setTaskProp,
  setTrigger,
  setWorkflowName,
  taskList,
  taskSupport,
  taskType,
  trigger,
} from './workflow.ts'

const WF = `kind: Workflow
metadata:
  name: on_won
  title: 赢单后
spec:
  document: {dsl: '1.1.0', namespace: crm, name: on-won, version: '1.0.0'}
  evaluate:
    language: cel
  schedule:
    on:
      one:
        with:
          type: com.example.paas.record.transitioned
          subject: crm/opportunity
          data: {transition: win}
  do:
    - check:   # 判断金额
        switch:
          - big:
              when: \${ event.data.record.total > 100000.0 }
              then: notifyBoss
          - default:
              then: createContract
    - createContract:
        call: zeokeel:1.0.0@default
        with:
          capability: crm.contract.create
          args: {opportunity: '\${ event.data.record.id }'}
        then: end
    - notifyBoss:
        call: zeokeel
        with: {capability: platform.notification.send, args: {toRole: crm/boss}}
    - loop:
        for: {each: item, in: '\${ input.items }'}
        do:
          - inner: {set: {x: 1}}
`
const wf = () => listResources(WF)[0]?.value as never
const edit = (fn: Parameters<typeof editResource>[2], src = WF) => editResource(src, 0, fn)
const names = (src: string, path: (string | number)[] = ['spec', 'do']) =>
  taskList(listResources(src)[0]?.value as never, path).map((t) => t.name)

describe('任务类型与子集（第 5.7.1 节）', () => {
  it.each([
    [{ call: 'zeokeel:1.0.0@default' }, 'call_zeokeel', 'mvp'],
    [{ call: 'zeokeel' }, 'call_zeokeel', 'mvp'],
    [{ call: 'http' }, 'call_http', 'p1'],
    [{ call: 'mcp' }, 'call_mcp', 'p2'],
    [{ call: 'grpc' }, 'call_other', 'unsupported'],
    [{ set: {} }, 'set', 'mvp'],
    [{ switch: [] }, 'switch', 'mvp'],
    [{ for: {}, do: [] }, 'for', 'mvp'],
    [{ try: [], catch: {} }, 'try', 'mvp'],
    [{ raise: {} }, 'raise', 'mvp'],
    [{ wait: {} }, 'wait', 'mvp'],
    [{ emit: {} }, 'emit', 'mvp'],
    [{ listen: {} }, 'listen', 'mvp'],
    [{ do: [] }, 'do', 'mvp'],
    [{ run: { script: {} } }, 'run_script', 'p1'],
    [{ run: { workflow: {} } }, 'run_workflow', 'p1'],
    [{ run: { shell: {} } }, 'run_other', 'unsupported'],
    [{ fork: {} }, 'fork', 'p1'],
    [{ weird: 1 }, 'unknown', 'unsupported'],
  ] as const)('%j → %s（%s）', (task, type, support) => {
    expect(taskType(task)).toBe(type)
    expect(taskSupport(type)).toBe(support)
  })
})

describe('taskList / trigger', () => {
  it('列出顶层与嵌套任务', () => {
    expect(taskList(wf(), ['spec', 'do']).map((t) => [t.name, t.type])).toEqual([
      ['check', 'switch'],
      ['createContract', 'call_zeokeel'],
      ['notifyBoss', 'call_zeokeel'],
      ['loop', 'for'],
    ])
    expect(taskList(wf(), ['spec', 'do', 3, 'loop', 'do']).map((t) => t.name)).toEqual(['inner'])
    expect(taskList(wf(), ['spec', 'do', 3, 'loop', 'do'])[0]?.path).toEqual([
      'spec',
      'do',
      3,
      'loop',
      'do',
      0,
      'inner',
    ])
  })

  it('触发方式：事件、定时、无', () => {
    expect(trigger(wf())).toEqual({
      kind: 'event',
      type: 'com.example.paas.record.transitioned',
      subject: 'crm/opportunity',
      data: { transition: 'win' },
    })
    expect(trigger({ spec: { schedule: { cron: '0 9 * * 1' } } } as never)).toEqual({ kind: 'cron', cron: '0 9 * * 1' })
    expect(trigger({ spec: {} } as never)).toEqual({ kind: 'none' })
  })
})

describe('flowGraph（流转关系：顺序、then、switch 分支）', () => {
  it('节点含开始、结束；边按 then / switch / 顺序生成', () => {
    const g = flowGraph(wf(), ['spec', 'do'])
    expect(g.nodes.map((n) => n.id)).toEqual(['__start', 'check', 'createContract', 'notifyBoss', 'loop', '__end'])
    expect(g.edges.map((e) => [e.source, e.target, e.label ?? ''])).toEqual([
      ['__start', 'check', ''],
      ['check', 'notifyBoss', 'big'],
      ['check', 'createContract', 'default'],
      ['createContract', '__end', ''],
      ['notifyBoss', 'loop', ''],
      ['loop', '__end', ''],
    ])
    expect(g.nodes.find((n) => n.id === 'loop')?.children).toBe(1)
  })

  it('then: exit 指向结束；raise 没有后继；空列表只有开始到结束', () => {
    const g = flowGraph({ spec: { do: [{ a: { raise: {} } }, { b: { set: {}, then: 'exit' } }] } } as never, [
      'spec',
      'do',
    ])
    expect(g.edges.map((e) => [e.source, e.target])).toEqual([
      ['__start', 'a'],
      ['b', '__end'],
    ])
    expect(flowGraph({ spec: { do: [] } } as never, ['spec', 'do']).edges.map((e) => [e.source, e.target])).toEqual([
      ['__start', '__end'],
    ])
  })
})

describe('流程编辑', () => {
  it('addTask 按类型生成模板，名称不冲突', () => {
    const out = edit((d) => {
      addTask(d, ['spec', 'do'], 'call_zeokeel', 'notifyBoss')
      addTask(d, ['spec', 'do'], 'wait')
    })
    expect(names(out)).toEqual(['check', 'createContract', 'notifyBoss', 'call', 'loop', 'wait'])
    const t = taskList(listResources(out)[0]?.value as never, ['spec', 'do'])
    expect(t[3]?.task).toEqual({ call: 'zeokeel:1.0.0@default', with: { capability: '', args: {} } })
    expect(t[5]?.task).toEqual({ wait: { seconds: 10 } })
    expect(out).toContain('# 判断金额')
  })

  it('renameTask 同时更新同一列表中的 then 引用', () => {
    const out = edit((d) => renameTask(d, ['spec', 'do'], 2, 'notifyManager'))
    expect(names(out)).toEqual(['check', 'createContract', 'notifyManager', 'loop'])
    expect(out).toContain('then: notifyManager')
    expect(() => edit((d) => renameTask(d, ['spec', 'do'], 2, 'check'))).toThrow()
  })

  it('removeTask 删除任务，指向它的 then 改为 continue', () => {
    const out = edit((d) => removeTask(d, ['spec', 'do'], 2))
    expect(names(out)).toEqual(['check', 'createContract', 'loop'])
    expect(out).not.toContain('notifyBoss')
    expect(out).toContain('then: continue')
  })

  it('moveTask 调整顺序', () => {
    const out = edit((d) => moveTask(d, ['spec', 'do'], 3, 0))
    expect(names(out)).toEqual(['loop', 'check', 'createContract', 'notifyBoss'])
  })

  it('setTaskProp 修改任务属性', () => {
    const out = edit((d) =>
      setTaskProp(d, ['spec', 'do', 1, 'createContract'], ['with', 'capability'], 'crm.contract.upsert'),
    )
    expect(out).toContain('capability: crm.contract.upsert')
  })

  it('connectTasks：普通任务写 then（连到自然后继时删除 then）；switch 新增分支', () => {
    let out = edit((d) => connectTasks(d, ['spec', 'do'], 'notifyBoss', 'createContract'))
    expect(
      flowGraph(listResources(out)[0]?.value as never, ['spec', 'do']).edges.map((e) => [e.source, e.target]),
    ).toContainEqual(['notifyBoss', 'createContract'])
    out = edit((d) => connectTasks(d, ['spec', 'do'], 'createContract', 'notifyBoss'))
    expect(out).not.toContain('then: end')
    out = edit((d) => connectTasks(d, ['spec', 'do'], 'check', 'loop'))
    const sw = taskList(listResources(out)[0]?.value as never, ['spec', 'do'])[0]?.task as { switch: unknown[] }
    expect(sw.switch).toHaveLength(3)
    expect(sw.switch[2]).toEqual({ case3: { when: '${ true }', then: 'loop' } })
    out = edit((d) => connectTasks(d, ['spec', 'do'], 'notifyBoss', '__end'))
    expect(
      flowGraph(listResources(out)[0]?.value as never, ['spec', 'do']).edges.map((e) => [e.source, e.target]),
    ).toContainEqual(['notifyBoss', '__end'])
    out = edit((d) => connectTasks(d, ['spec', 'do'], 'loop', '__end'))
    expect(out).toBe(WF)
  })

  it('addSwitchCase 新增分支', () => {
    const out = edit((d) => addSwitchCase(d, ['spec', 'do', 0, 'check'], 'continue'))
    expect(out).toContain('case3:')
  })

  it('setTrigger 写入事件 / 定时触发', () => {
    const out = edit((d) => setTrigger(d, { kind: 'cron', cron: '0 9 * * *' }))
    expect(trigger(listResources(out)[0]?.value as never)).toEqual({ kind: 'cron', cron: '0 9 * * *' })
    const out2 = edit((d) => setTrigger(d, { kind: 'event', type: 't', subject: 'crm/a' }))
    expect(trigger(listResources(out2)[0]?.value as never)).toEqual({ kind: 'event', type: 't', subject: 'crm/a' })
    const out3 = edit((d) => setTrigger(d, { kind: 'none' }))
    expect(out3).not.toContain('schedule')
  })

  it('setWorkflowName 同步 document.name（_ 替换为 -，第 5.7 节第 4 条）', () => {
    const out = edit((d) => setWorkflowName(d, 'on_big_win'))
    expect(out).toContain('name: on_big_win')
    expect(out).toContain('name: on-big-win')
  })

  it('newWorkflow 生成文档标识与 CEL 求值设置', () => {
    expect(newWorkflow('paas.example.com/v1', 'crm', 'daily_report', '日报')).toEqual({
      apiVersion: 'paas.example.com/v1',
      kind: 'Workflow',
      metadata: { name: 'daily_report', title: '日报' },
      spec: {
        document: { dsl: '1.1.0', namespace: 'crm', name: 'daily-report', version: '1.0.0' },
        evaluate: { language: 'cel' },
        do: [],
      },
    })
  })
})
