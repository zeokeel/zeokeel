// biome-ignore-all lint/suspicious/noTemplateCurlyInString: Open Workflow 运行时表达式 ${ … }

import { ZkThemeProvider } from '@zeokeel/ui'
import { describe, expect, it } from 'vitest'
import { localizeDiagnostics } from '../diagnostics.ts'
import { listResources } from '../source.ts'
import { render } from '../testing.tsx'
import { ApprovalDesigner, ApprovalStepEditor } from './ApprovalDesigner.tsx'
import { FlowCanvas, flowEdges, flowNodes } from './FlowCanvas.tsx'
import { FormDesigner } from './FormDesigner.tsx'
import { ModelingWorkbench } from './ModelingWorkbench.tsx'
import { NavigationDesigner } from './NavigationDesigner.tsx'
import { ObjectDesigner } from './ObjectDesigner.tsx'
import { RelationGraphView } from './RelationGraphView.tsx'
import { StateMachineDesigner } from './StateMachineDesigner.tsx'
import { ViewDesigner } from './ViewDesigner.tsx'
import { WorkflowDesigner } from './WorkflowDesigner.tsx'

const SRC = `apiVersion: zeokeel.com/v1
kind: Application
metadata: {name: crm, title: CRM}
spec: {timezone: Asia/Shanghai}
---
apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: customer, title: 客户}
spec:
  titleField: name
  schema:
    type: object
    required: [name]
    properties:
      name: {type: string, title: 客户名称, maxLength: 200}
  relations:
    opportunities: {object: opportunity, field: customer, title: 商机}
---
apiVersion: zeokeel.com/v1
kind: Object
metadata: {name: opportunity, title: 商机}
spec:
  titleField: name
  schema:
    type: object
    properties:
      name: {type: string, title: 商机名称}
      customer: {type: string, format: uuid, title: 所属客户, x-zeokeel-ref: {object: customer}}
      stage:
        type: string
        title: 阶段
        oneOf: [{const: lead, title: 线索}, {const: won, title: 赢单}]
  stateMachine:
    field: stage
    initial: lead
    transitions:
      - {name: win, title: 赢单流转, from: [lead], to: won, guard: "self.name != ''", guardMessage: 需要名称}
---
apiVersion: zeokeel.com/v1
kind: Workflow
metadata: {name: on_won, title: 赢单后}
spec:
  document: {dsl: '1.1.0', namespace: crm, name: on-won, version: '1.0.0'}
  evaluate: {language: cel}
  schedule: {cron: '0 9 * * *'}
  do:
    - notifyFinance:
        call: zeokeel:1.0.0@default
        with: {capability: platform.notification.send, args: {}}
---
apiVersion: zeokeel.com/v1
kind: Approval
metadata: {name: big_deal, title: 大额审批}
spec:
  object: opportunity
  steps:
    - {name: director, title: 销售总监, assignees: [{managerOf: self.owner_id}], mode: single}
---
apiVersion: zeokeel.com/v1
kind: Form
metadata: {name: opportunity_form, title: 商机表单}
spec:
  object: opportunity
  uischema:
    type: VerticalLayout
    elements:
      - {type: Group, label: 基本信息, elements: [{type: Control, scope: "#/properties/name"}]}
---
apiVersion: zeokeel.com/v1
kind: View
metadata: {name: pipeline, title: 商机看板}
spec:
  object: opportunity
  type: kanban
  kanban: {groupBy: stage, card: [name]}
---
apiVersion: zeokeel.com/v1
kind: Navigation
metadata: {name: main, title: 主菜单}
spec:
  items:
    - title: 销售
      children: [{object: customer}, {view: pipeline}]
`
const resources = listResources(SRC)
const byName = (kind: string, name: string) => resources.find((r) => r.kind === kind && r.name === name) as never
const props = (kind: string, name: string) => ({
  resource: byName(kind, name),
  resources,
  edit: () => true,
  diagnostics: [],
})

describe('设计器渲染（SSR）', () => {
  it('FlowCanvas 渲染节点标签与可访问名称', async () => {
    const html = await render(
      <FlowCanvas ariaLabel="测试画布" nodes={[{ id: 'a', label: '节点甲', position: { x: 0, y: 0 } }]} edges={[]} />,
    )
    expect(html).toContain('aria-label="测试画布"')
    expect(html).toContain('节点甲')
  })

  it('ObjectDesigner：字段列表、类型标签、引用目标与字段编辑器', async () => {
    const html = await render(<ObjectDesigner {...props('Object', 'opportunity')} />)
    expect(html).toContain('商机名称')
    expect(html).toContain('关联记录')
    expect(html).toContain('→ 客户')
    expect(html).toContain('data-testid="field-editor"')
  })

  it('ObjectDesigner：字段表（ADR-140）必填用规范的红色星号，表头写 "字段"；属性面板在中等宽度下沉到字段表下方', async () => {
    const html = await render(<ObjectDesigner {...props('Object', 'customer')} />)
    expect(html).toContain('data-zk="required-mark"')
    expect(html).not.toContain('>✓<')
    expect(html).toMatch(/<th[^>]*>字段<\/th>/)
    // 字段表与属性面板：xl（≥ 1200）以下各占整行
    expect(html.match(/ant-col-xs-24 ant-col-xl-\d+/g)?.length).toBeGreaterThanOrEqual(2)
    // 程序名（英文标识）不被拆成两行
    expect(html).toContain('word-break:keep-all')
  })

  it('ObjectDesigner：字段的稳定 ID 不在标题旁显示，收在 "高级" 折叠区（ADR-132）', async () => {
    const src = SRC.replace(
      'name: {type: string, title: 商机名称}',
      'name: {type: string, title: 商机名称, x-zeokeel-id: fld_01ABC}',
    )
    const rs = listResources(src)
    const resource = rs.find((r) => r.kind === 'Object' && r.name === 'opportunity') as never
    const html = await render(<ObjectDesigner resource={resource} resources={rs} edit={() => true} diagnostics={[]} />)
    expect(html).toContain('data-testid="field-editor"')
    expect(html).not.toContain('fld_01ABC')
    expect(html).toContain('data-zk="field-advanced"')
  })

  it('ObjectDesigner：服务时限与所属公司有独立分组（ADR-091、095）', async () => {
    const html = await render(<ObjectDesigner {...props('Object', 'opportunity')} />)
    expect(html).toContain('服务时限与所属公司')
  })

  it('ObjectDesigner：字段的诊断显示为徽标', async () => {
    const ds = localizeDiagnostics(SRC, [
      {
        severity: 'error',
        step: 3,
        code: 'x',
        doc: 2,
        kind: 'Object',
        name: 'opportunity',
        path: '/spec/schema/properties/name/title',
        message: '标题太长了',
      },
    ])
    const html = await render(<ObjectDesigner {...props('Object', 'opportunity')} diagnostics={ds} />)
    expect(html).toContain('标题太长了')
  })

  it('StateMachineDesigner：状态节点与流转边', async () => {
    const r = byName('Object', 'opportunity') as { value: never }
    const html = await render(
      <StateMachineDesigner obj={r.value} resources={resources} edit={() => true} diagnostics={[]} />,
    )
    expect(html).toContain('线索')
    expect(html).toContain('赢单')
    expect(html).toContain('状态机图')
  })

  it('StateMachineDesigner：没有状态机时提示用 enum 字段启用', async () => {
    const r = byName('Object', 'customer') as { value: never }
    const html = await render(
      <StateMachineDesigner obj={r.value} resources={resources} edit={() => true} diagnostics={[]} />,
    )
    expect(html).toContain('需要先添加一个单选')
  })

  it('RelationGraphView：对象节点', async () => {
    const html = await render(<RelationGraphView resources={resources} />)
    expect(html).toContain('客户')
    expect(html).toContain('商机')
  })

  it('RelationGraphView：只读（没有 onAddRef，向导预览）时不提示拖线新建、节点不可连线（走查）', async () => {
    const ro = await render(<RelationGraphView resources={resources} onOpen={() => {}} />)
    expect(ro).not.toContain('拖线')
    expect(ro).toContain('双击对象查看字段')
    expect(ro).not.toMatch(/react-flow__handle[^"]* connectable[ "]/)
    // 只读画布不显示连接点圆点（连线位置仍由连接点决定，只是透明）
    expect(ro).toContain('--xy-handle-background-color:transparent')
    const rw = await render(<RelationGraphView resources={resources} onAddRef={() => {}} onOpen={() => {}} />)
    expect(rw).toContain('拖线')
    expect(rw).toMatch(/react-flow__handle[^"]* connectable[ "]/)
    expect(rw).not.toContain('--xy-handle-background-color:transparent')
  })

  it('WorkflowDesigner：触发方式与任务节点', async () => {
    const html = await render(<WorkflowDesigner {...props('Workflow', 'on_won')} />)
    expect(html).toContain('0 9 * * *')
    expect(html).toContain('notifyFinance')
    expect(html).toContain('调用能力')
  })

  it('ApprovalDesigner：步骤节点与设置', async () => {
    const html = await render(<ApprovalDesigner {...props('Approval', 'big_deal')} />)
    expect(html).toContain('销售总监')
    expect(html).toContain('审批设置')
  })

  it('ApprovalDesigner：并行分支、逐级上级、抄送与拒绝去向（ADR-072～074）', async () => {
    const src = `apiVersion: zeokeel.com/v1
kind: Approval
metadata: {name: claim, title: 报销审批}
spec:
  object: opportunity
  onReject: {to: any_previous, resubmit: to_returner}
  steps:
    - name: line_managers
      title: 逐级审批
      assignees: [{managerChain: {of: self.owner_id, untilLevel: 5, maxLevels: 6}}]
    - name: joint
      title: 部门与财务会审
      join: any
      parallel:
        - {name: dept, title: 部门, assignees: [{departmentLeader: {department: self.dept}}]}
        - {name: finance, title: 财务, assignees: [{role: finance}], mode: any}
      cc: [{field: owner_id}]
      ccOn: finished
`
    const r = listResources(src)[0] as never
    const html = await render(<ApprovalDesigner resource={r} resources={[r]} edit={() => true} diagnostics={[]} />)
    expect(html).toContain('任一已完成步骤')
    expect(html).toContain('直接回到退回人')
    expect(html).toContain('逐级上级')
    expect(html).toContain('并行')
    expect(html).toContain('任一分支通过')
    expect(html).toContain('抄送 1 项')
  })

  it('ApprovalStepEditor：并行分支编辑、链式审批人参数、抄送与可填字段', async () => {
    const step = {
      name: 'joint',
      title: '会审',
      join: 'all' as const,
      parallel: [
        {
          name: 'dept',
          title: '部门',
          assignees: [{ managerChain: { of: 'self.owner_id', untilLevel: 5, maxLevels: 6 } }],
        },
        { name: 'finance', title: '财务', assignees: [{ position: { code: 'CFO' } }], mode: 'any' as const },
      ],
      cc: [{ role: 'auditor' }],
      ccOn: 'enter' as const,
      editableFields: ['name'],
      approverRequired: ['name'],
    }
    const html = await render(
      <ApprovalStepEditor
        step={step}
        index={0}
        roles={['auditor']}
        userFields={[]}
        fields={[{ value: 'name', label: '商机名称' }]}
        edit={() => true}
        onRenamed={() => {}}
        onRemoved={() => {}}
      />,
    )
    for (const s of [
      '并行审批',
      '全部分支通过',
      '部门',
      '财务',
      '从谁的上级开始',
      '审到哪一职级为止',
      'value="5"',
      '岗位编码',
      'CFO',
      '抄送',
      '进入该步骤时',
      '审批人可填写的字段',
      '审批时必填',
      '商机名称',
      '添加分支',
    ])
      expect(html, s).toContain(s)
  })

  it('FormDesigner：布局树与未使用的字段', async () => {
    const html = await render(<FormDesigner {...props('Form', 'opportunity_form')} />)
    expect(html).toContain('Group: 基本信息')
    // 未使用的字段出现在添加元素区
    expect(html).toContain('所属客户')
    expect(html).toContain('data-action="preview"')
  })

  it('ViewDesigner：看板配置', async () => {
    const html = await render(<ViewDesigner {...props('View', 'pipeline')} />)
    expect(html).toContain('分列字段')
  })

  it('ViewDesigner：表格视图的列宽输入框为空时显示占位「自动」', async () => {
    const src = SRC.replace(
      '  type: kanban\n  kanban: {groupBy: stage, card: [name]}',
      '  type: table\n  table: {columns: [name]}',
    )
    const rs = listResources(src)
    const html = await render(
      <ViewDesigner
        resource={rs.find((r) => r.name === 'pipeline') as never}
        resources={rs}
        edit={() => true}
        diagnostics={[]}
      />,
    )
    expect(html).toContain('aria-label="列宽"')
    expect(html).toContain('placeholder="自动"')
  })

  it('NavigationDesigner：菜单树', async () => {
    const html = await render(<NavigationDesigner {...props('Navigation', 'main')} />)
    expect(html).toContain('销售')
    expect(html).toContain('商机看板')
  })

  it('ModelingWorkbench：资源目录、可视化 / YAML 切换、工具栏', async () => {
    const html = await render(
      <ModelingWorkbench
        app="crm"
        source={SRC}
        onChange={() => {}}
        kindSchemas={{}}
        toolbar={<span>工具栏占位</span>}
        initialSelection="Object/opportunity"
      />,
    )
    expect(html).toContain('对象关系图')
    expect(html).toContain('工具栏占位')
    // 位于控制台外壳的 main 内：自身不能再渲染 <main>
    expect(html).not.toMatch(/<main\b/)
    expect(html).toContain('可视化')
    expect(html).toContain('YAML')
    expect(html).toContain('data-testid="field-editor"')
  })

  it('ModelingWorkbench：不支持可视化的 kind 只显示 YAML 视图', async () => {
    const html = await render(
      <ModelingWorkbench
        app="crm"
        source={SRC}
        onChange={() => {}}
        kindSchemas={{}}
        initialSelection="Application/crm"
      />,
    )
    expect(html).toContain('data-testid="dsl-editor"')
  })

  it('英文界面', async () => {
    const html = await render(<WorkflowDesigner {...props('Workflow', 'on_won')} />, 'en-US')
    expect(html).toContain('Trigger')
  })

  it('节点位置：读取注解 <api-group>/layout 中保存的坐标', async () => {
    const lay = (graphs: object) => `  annotations:\n    zeokeel.com/layout: '${JSON.stringify(graphs)}'\n`
    const src = SRC.replace(
      'metadata: {name: opportunity, title: 商机}\n',
      `metadata:\n  name: opportunity\n  title: 商机\n${lay({ stateMachine: { won: [333, 444] }, relations: { self: [555, 666] } })}`,
    )
      .replace(
        'metadata: {name: on_won, title: 赢单后}\n',
        `metadata:\n  name: on_won\n  title: 赢单后\n${lay({ workflow: { notifyFinance: [111, 222] } })}`,
      )
      .replace(
        'metadata: {name: big_deal, title: 大额审批}\n',
        `metadata:\n  name: big_deal\n  title: 大额审批\n${lay({ approval: { director: [777, 888] } })}`,
      )
    const rs = listResources(src)
    const get = (k: string, n: string) => rs.find((r) => r.kind === k && r.name === n) as never
    const p = (k: string, n: string) => ({ resource: get(k, n), resources: rs, edit: () => true, diagnostics: [] })
    const sm = await render(
      <StateMachineDesigner
        obj={(get('Object', 'opportunity') as { value: never }).value}
        resources={rs}
        edit={() => true}
        diagnostics={[]}
      />,
    )
    expect(sm).toContain('translate(333px,444px)')
    expect(await render(<RelationGraphView resources={rs} />)).toContain('translate(555px,666px)')
    expect(await render(<WorkflowDesigner {...p('Workflow', 'on_won')} />)).toContain('translate(111px,222px)')
    expect(await render(<ApprovalDesigner {...p('Approval', 'big_deal')} />)).toContain('translate(777px,888px)')
  })

  it('ModelingWorkbench：字段改名后需要手动确认的位置列表', async () => {
    const html = await render(
      <ModelingWorkbench
        app="crm"
        source={SRC}
        onChange={() => {}}
        kindSchemas={{}}
        initialSelection="Object/opportunity"
        initialManualRefs={[
          {
            resource: 'Workflow/on_won',
            kind: 'Workflow',
            name: 'on_won',
            index: 3,
            path: '/spec/do/0',
            snippet: '${ x.name }',
            line: 9,
          },
        ]}
      />,
    )
    expect(html).toContain('可能引用了旧字段名')
    expect(html).toContain('data-action="locate"')
  })
})

describe('构建工作室的聚焦入口（第 12.2 节）', () => {
  const wb = (extra: Partial<Parameters<typeof ModelingWorkbench>[0]>) =>
    render(<ModelingWorkbench app="crm" source={SRC} onChange={() => {}} kindSchemas={{}} {...extra} />)

  it('数据模型：只列对象与关系图，默认选中第一个对象', async () => {
    const html = await wb({ kinds: ['Object'] })
    expect(html).toContain('对象关系图')
    expect(html).toContain('data-testid="field-editor"')
    expect(html).toContain('客户名称')
    expect(html).not.toContain('大额审批')
    expect(html).not.toContain('商机看板')
  })

  it('流程与审批：只列流程与审批，不显示关系图', async () => {
    const html = await wb({ kinds: ['Workflow', 'Approval'] })
    expect(html).toContain('赢单后')
    expect(html).toContain('大额审批')
    expect(html).not.toContain('对象关系图')
    expect(html).not.toContain('商机看板')
    expect(html).not.toContain('data-testid="field-editor"')
  })

  it('页面与导航：只列视图、表单与导航', async () => {
    const html = await wb({ kinds: ['View', 'Form', 'Navigation'] })
    expect(html).toContain('商机看板')
    expect(html).toContain('主菜单')
    expect(html).not.toContain('大额审批')
    expect(html).not.toContain('对象关系图')
  })

  it('聚焦的 kind 没有资源时提示新建', async () => {
    const src = SRC.split('---').filter((d) => !d.includes('kind: Workflow') && !d.includes('kind: Approval'))
    const html = await render(
      <ModelingWorkbench
        app="crm"
        source={src.join('---')}
        onChange={() => {}}
        kindSchemas={{}}
        kinds={['Workflow', 'Approval']}
      />,
    )
    expect(html).toContain('data-zk="workbench-empty"')
  })

  it('不向构建者展示稳定 ID 与程序名；说明的提示不提 MCP', async () => {
    const src = SRC.replace(
      'metadata: {name: pipeline, title: 商机看板}',
      'metadata: {name: pipeline, id: viw_01ABCDEF, title: 商机看板}',
    )
    const html = await render(
      <ModelingWorkbench
        app="crm"
        source={src}
        onChange={() => {}}
        kindSchemas={{}}
        initialSelection="View/pipeline"
      />,
    )
    expect(html).not.toContain('viw_01ABCDEF')
    expect(html).not.toContain('MCP')
    expect(html).toContain('商机看板')
  })

  it('视图设计器：对象与系统字段按显示名列出，默认过滤收在高级设置中', async () => {
    const src = SRC.replace(
      'kanban: {groupBy: stage, card: [name]}',
      'kanban: {groupBy: stage, card: [name]}\n  sort: [{field: owner_id, dir: asc}]\n  filter: {field: stage, op: eq, value: won}',
    )
    const rs = listResources(src)
    const html = await render(
      <ViewDesigner
        resource={rs.find((r) => r.name === 'pipeline') as never}
        resources={rs}
        edit={() => true}
        diagnostics={[]}
      />,
    )
    expect(html).toContain('负责人')
    expect(html).not.toContain('owner_id')
    expect(html).not.toContain('>opportunity<')
    expect(html).not.toContain('op: eq')
  })

  it('FlowCanvas：暗色主题下画布（背景点、缩放控件）跟随暗色', async () => {
    const html = await render(
      <ZkThemeProvider scheme="dark">
        <FlowCanvas ariaLabel="测试画布" nodes={[{ id: 'a', label: '节点甲', position: { x: 0, y: 0 } }]} edges={[]} />
      </ZkThemeProvider>,
    )
    expect(html).toMatch(/class="[^"]*react-flow[^"]*\bdark\b/)
  })

  it('FlowCanvas：连线标签与节点文字走主题变量（暗色下不出现白底黑字）', () => {
    const [e] = flowEdges([{ id: 'e', source: 'a', target: 'b', label: '所属客户' }], undefined)
    expect(e?.labelShowBg).toBe(true)
    expect(String(e?.labelBgStyle?.fill)).toContain('--zk-color-bg-elevated')
    expect(String(e?.labelStyle?.fill)).toContain('--zk-color-text')
    const [n] = flowNodes([{ id: 'a', label: '甲', position: { x: 0, y: 0 } }], {}, undefined, false)
    expect(String(n?.style?.color)).toContain('--zk-color-text')
  })

  it('FlowCanvas：横向分层的图（关系图）连线从左右两侧进出，不绕到节点上下方', () => {
    const [n] = flowNodes([{ id: 'a', label: '甲', position: { x: 0, y: 0 } }], {}, undefined, false, {
      source: 'left',
      target: 'right',
    })
    expect(n?.sourcePosition).toBe('left')
    expect(n?.targetPosition).toBe('right')
    const [d] = flowNodes([{ id: 'a', label: '甲', position: { x: 0, y: 0 } }], {}, undefined, false)
    expect(d?.sourcePosition).toBeUndefined()
  })

  it('FlowCanvas：节点带上已测得的尺寸（走查：点选节点后节点数组重建、尺寸丢失，节点暂时隐藏，双击落到画布上）', () => {
    const sizes = { a: { width: 200, height: 77 } }
    const [n] = flowNodes([{ id: 'a', label: '甲', position: { x: 0, y: 0 } }], {}, undefined, false, undefined, sizes)
    expect(n?.measured).toEqual({ width: 200, height: 77 })
    const [m] = flowNodes([{ id: 'b', label: '乙', position: { x: 0, y: 0 } }], {}, undefined, false, undefined, sizes)
    expect(m?.measured).toBeUndefined()
  })

  it('FlowCanvas：不显示 React Flow 水印', async () => {
    const html = await render(
      <FlowCanvas ariaLabel="测试画布" nodes={[{ id: 'a', label: '节点甲', position: { x: 0, y: 0 } }]} edges={[]} />,
    )
    expect(html).not.toContain('react-flow__attribution')
  })
})
