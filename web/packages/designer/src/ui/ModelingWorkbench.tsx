// 可视化建模工作台：资源目录 + 各 kind 的设计器 + YAML 视图。唯一状态是完整的 DSL 源文本（source）：
// 可视化编辑经 editResource 写回文本（保留注释与键顺序），YAML 视图直接编辑该资源的文本，两者始终一致。

import { DeleteOutlined, PlusOutlined } from '@ant-design/icons'
import { DslEditor, type KindSchema } from '@zeokeel/dsl-editor'
import { EmptyState, errorText, StatusTag, useColorScheme } from '@zeokeel/ui'
import {
  Alert,
  App,
  Badge,
  Button,
  Card,
  Collapse,
  Form,
  Input,
  Layout,
  Menu,
  Modal,
  Popconfirm,
  Segmented,
  Select,
  Space,
  Typography,
} from 'antd'
import { type ReactNode, useRef, useState } from 'react'
import {
  catalog,
  createResource,
  DESIGNABLE_KINDS,
  type DesignableKind,
  isDesignable,
  renameResource,
  setMetadata,
} from '../catalog.ts'
import { diagnosticsOf, type LocalDiagnostic, summarize } from '../diagnostics.ts'
import { writeLayout } from '../layout.ts'
import { checkName, type NameKind } from '../names.ts'
import { addField, setFieldProp } from '../object.ts'
import type { ManualRef } from '../references.ts'
import type { XY } from '../relations.ts'
import {
  editResource,
  listResources,
  type ResourceEntry,
  removeResource,
  replaceResourceText,
  resourceText,
  type YamlDoc,
} from '../source.ts'
import { VIEW_TYPES, type ViewType } from '../view.ts'
import { uniqueName } from '../yamledit.ts'
import { ApprovalDesigner } from './ApprovalDesigner.tsx'
import { TextField } from './controls.tsx'
import { FormDesigner } from './FormDesigner.tsx'
import { useT } from './i18n.ts'
import { ManualRefsList } from './ManualRefsList.tsx'
import { NavigationDesigner } from './NavigationDesigner.tsx'
import { ObjectDesigner } from './ObjectDesigner.tsx'
import { RelationGraphView } from './RelationGraphView.tsx'
import type { DesignerProps } from './types.ts'
import { ViewDesigner } from './ViewDesigner.tsx'
import { WorkflowDesigner } from './WorkflowDesigner.tsx'

export interface ModelingWorkbenchProps {
  app: string
  /** 完整的 DSL 源文本（多文档 YAML），唯一状态源。 */
  source: string
  onChange: (source: string) => void
  /** <app>.dsl.schema 返回的各 kind 的 JSON Schema（YAML 视图的补全与校验）。 */
  kindSchemas: Readonly<Record<string, KindSchema>>
  /** 已按当前文本定位的诊断（localizeDiagnostics）。 */
  diagnostics?: readonly LocalDiagnostic[]
  /** 顶部工具栏（保存、校验、发布等由调用方提供）。 */
  toolbar?: ReactNode
  /** 选中的资源（"<kind>/<name>"，或 "relations" 表示关系图）。 */
  initialSelection?: string
  /** 初始的 "需要手动确认的引用" 列表（字段改名后产生，见 findManualRefs）。 */
  initialManualRefs?: readonly ManualRef[]
  /**
   * 只列出这些 kind 的资源（构建工作室的聚焦入口：数据模型 / 流程与审批 / 页面与导航，第 12.2 节）。
   * 列表含 Object 时才显示对象关系图；新建资源也只能选这些 kind。不给出时列出全部资源。
   */
  kinds?: readonly string[]
  /** 选中的资源变化（"<kind>/<name>" 或 "relations"），用于同步深链接地址。 */
  onSelectionChange?: (selection: string) => void
}

type Sel = { kind: string; name: string; index: number } | 'relations' | undefined

const NAME_KIND: Record<string, NameKind> = { Object: 'object', Approval: 'approval', Role: 'role' }

const DESIGNERS: Record<DesignableKind, (p: DesignerProps<never>) => ReactNode> = {
  Object: ObjectDesigner,
  Workflow: WorkflowDesigner,
  Approval: ApprovalDesigner,
  Form: FormDesigner,
  View: ViewDesigner,
  Navigation: NavigationDesigner,
}

function resolve(resources: readonly ResourceEntry[], sel: Sel): ResourceEntry | undefined {
  if (!sel || sel === 'relations') return undefined
  return (
    resources.find((r) => r.kind === sel.kind && r.name === sel.name) ??
    resources.find((r) => r.index === sel.index && r.kind === sel.kind)
  )
}

/** 资源的显示名（没有时用程序名）。 */
function titleOf(r: ResourceEntry): string {
  return (r.value.metadata as { title?: string } | undefined)?.title || r.name
}

/** 初始选中：给出的资源（须在列出的范围内）→ 第一个可设计的资源 → 关系图（允许时）。 */
function initialSel(visible: readonly ResourceEntry[], selection: string | undefined, relations: boolean): Sel {
  if (selection === 'relations' && relations) return 'relations'
  const [k, n] = (selection ?? '').split('/')
  const r = visible.find((x) => x.kind === k && x.name === n) ?? visible.find((x) => isDesignable(x.kind))
  if (r) return { kind: r.kind, name: r.name, index: r.index }
  return relations ? 'relations' : undefined
}

function NewResourceModal({
  open,
  resources,
  onCancel,
  onCreate,
  kinds,
}: {
  open: boolean
  kinds: readonly DesignableKind[]
  resources: readonly ResourceEntry[]
  onCancel: () => void
  onCreate: (
    kind: DesignableKind,
    input: { name: string; title: string; object?: string; viewType?: ViewType },
  ) => boolean
}) {
  const t = useT()
  const [kind, setKind] = useState<DesignableKind>(kinds[0] ?? 'Object')
  const [name, setName] = useState('')
  const [title, setTitle] = useState('')
  const [object, setObject] = useState<string>()
  const [viewType, setViewType] = useState<ViewType>('table')
  const objects = resources.filter((r) => r.kind === 'Object')
  const nameErr = name ? checkName(NAME_KIND[kind] ?? 'resource', name) : undefined
  const needsObject = kind === 'Form' || kind === 'View' || kind === 'Approval'
  return (
    <Modal
      open={open}
      title={t('designer.workbench.newResource')}
      onCancel={onCancel}
      okButtonProps={{
        disabled: !name || !title || Boolean(nameErr) || (needsObject && kind !== 'Approval' && !object),
      }}
      onOk={() => {
        const input: { name: string; title: string; object?: string; viewType?: ViewType } = { name, title }
        if (object) input.object = object
        if (kind === 'View') input.viewType = viewType
        if (onCreate(kind, input)) {
          setName('')
          setTitle('')
        }
      }}
    >
      <Form layout="vertical">
        <Form.Item label={t('designer.workbench.kind')}>
          <Select
            value={kind}
            aria-label={t('designer.workbench.kind')}
            onChange={setKind}
            options={kinds.map((k) => ({ value: k, label: t(`designer.kinds.${k}`) }))}
          />
        </Form.Item>
        <Form.Item
          label={t('designer.workbench.name')}
          help={nameErr ? t(`designer.name.${nameErr}`) : t('designer.workbench.nameHelp')}
          validateStatus={nameErr ? 'error' : undefined}
        >
          <Input
            value={name}
            onChange={(e) => setName(e.target.value.trim())}
            aria-label={t('designer.workbench.name')}
          />
        </Form.Item>
        <Form.Item label={t('designer.workbench.title')}>
          <Input value={title} onChange={(e) => setTitle(e.target.value)} aria-label={t('designer.workbench.title')} />
        </Form.Item>
        {needsObject && (
          <Form.Item label={t('designer.workbench.object')}>
            <Select
              value={object}
              aria-label={t('designer.workbench.object')}
              onChange={setObject}
              options={objects.map((o) => ({ value: o.name, label: titleOf(o) }))}
            />
          </Form.Item>
        )}
        {kind === 'View' && (
          <Form.Item label={t('designer.view.type')}>
            <Select
              value={viewType}
              aria-label={t('designer.view.type')}
              onChange={setViewType}
              options={VIEW_TYPES.map((v) => ({ value: v, label: t(`designer.view.types.${v}`) }))}
            />
          </Form.Item>
        )}
      </Form>
    </Modal>
  )
}

export function ModelingWorkbench({
  app,
  source,
  onChange,
  kindSchemas,
  diagnostics = [],
  toolbar,
  initialSelection,
  initialManualRefs,
  kinds,
  onSelectionChange,
}: ModelingWorkbenchProps) {
  const t = useT()
  const scheme = useColorScheme()
  const { message } = App.useApp()
  const resources = listResources(source)
  const visible = kinds ? resources.filter((r) => kinds.includes(r.kind)) : resources
  const showRelations = !kinds || kinds.includes('Object')
  const creatable = kinds ? DESIGNABLE_KINDS.filter((k) => kinds.includes(k)) : [...DESIGNABLE_KINDS]
  const [sel, setSelState] = useState<Sel>(() => initialSel(visible, initialSelection, showRelations))
  // 地址中的选中项变化（深链接、浏览器前进后退）时跟随
  const [lastInitial, setLastInitial] = useState(initialSelection)
  if (initialSelection !== lastInitial) {
    setLastInitial(initialSelection)
    if (initialSelection !== undefined) setSelState(initialSel(visible, initialSelection, showRelations))
  }
  const setSel = (s: Sel) => {
    setSelState(s)
    if (s) onSelectionChange?.(s === 'relations' ? 'relations' : `${s.kind}/${s.name}`)
  }
  const [mode, setMode] = useState<'visual' | 'yaml'>('visual')
  const [manualRefs, setManualRefs] = useState<readonly ManualRef[]>(initialManualRefs ?? [])
  const [reveal, setReveal] = useState<number>()
  const [creating, setCreating] = useState(false)
  // 最新的源文本：同一轮渲染内连续编辑时基于上一次编辑的结果
  const latest = useRef(source)
  latest.current = source

  const apply = (next: string) => {
    latest.current = next
    onChange(next)
  }
  const run = (fn: () => string): boolean => {
    try {
      apply(fn())
      return true
    } catch (e) {
      void message.error(errorText(t, e))
      return false
    }
  }
  const current = resolve(resources, sel)
  const select = (r: ResourceEntry) => {
    setReveal(undefined)
    setSel({ kind: r.kind, name: r.name, index: r.index })
  }
  const locate = (ref: ManualRef) => {
    const r = resources.find((x) => x.kind === ref.kind && x.name === ref.name) ?? resources[ref.index]
    if (!r) return
    setSel({ kind: r.kind, name: r.name, index: r.index })
    setMode('yaml')
    setReveal(ref.line)
  }
  const editOf = (index: number) => (fn: (doc: YamlDoc) => void) => run(() => editResource(latest.current, index, fn))

  const open = (kind: string, name: string) => {
    const r = resources.find((x) => x.kind === kind && x.name === name)
    if (r) select(r)
  }
  const moveObject = (name: string, xy: XY) => {
    const r = resources.find((x) => x.kind === 'Object' && x.name === name)
    if (r) editOf(r.index)((d) => writeLayout(d, 'relations', { self: xy }, ['self']))
  }
  const addRef = (from: string, to: string) => {
    const r = resources.find((x) => x.kind === 'Object' && x.name === from)
    if (!r) return
    const fields = Object.keys(
      (r.value.spec as { schema?: { properties?: object } } | undefined)?.schema?.properties ?? {},
    )
    const fname = uniqueName(to, fields)
    const title = String(
      (resources.find((x) => x.kind === 'Object' && x.name === to)?.value.metadata as { title?: string } | undefined)
        ?.title ?? to,
    )
    if (
      editOf(r.index)((d) => {
        addField(d, fname, 'ref', title)
        setFieldProp(d, fname, 'x-zeokeel-ref', { object: to })
      })
    ) {
      void message.success(t('designer.relations.refAdded', { field: `${from}.${fname}` }))
    }
  }

  const diagCount = (r: ResourceEntry) => summarize(diagnostics.filter((d) => d.resource === `${r.kind}/${r.name}`))
  const global = diagnostics.filter((d) => !d.resource)
  const groups = catalog(visible)
  const menuItems = [
    ...(showRelations ? [{ key: 'relations', label: t('designer.workbench.relations') }] : []),
    ...groups.map((g) => ({
      key: `group:${g.kind}`,
      type: 'group' as const,
      label: t(`designer.kinds.${g.kind}`, { defaultValue: g.kind }),
      children: g.items.map((r) => {
        const c = diagCount(r)
        const title = (r.value.metadata as { title?: string } | undefined)?.title
        return {
          key: `${r.kind}/${r.name}#${r.index}`,
          label: (
            <Badge count={c.errors} size="small" offset={[10, 0]}>
              <span>
                {title ?? r.name}
                {r.errors.length > 0 && (
                  <StatusTag tone="error" style={{ marginLeft: 4 }}>
                    YAML
                  </StatusTag>
                )}
              </span>
            </Badge>
          ),
        }
      }),
    })),
  ]
  const selectedKey =
    sel === 'relations' ? 'relations' : current ? `${current.kind}/${current.name}#${current.index}` : ''

  let body: ReactNode
  if (sel === 'relations') {
    body = <RelationGraphView resources={resources} onOpen={open} onAddRef={addRef} onMoved={moveObject} />
  } else if (!current && visible.length === 0) {
    body = (
      <div data-zk="workbench-empty">
        <EmptyState
          illustration="start"
          title={t('designer.workbench.emptyKinds', {
            kinds: creatable.map((k) => t(`designer.kinds.${k}`)).join(t('designer.common.listSep')),
          })}
          action={
            <Button type="primary" icon={<PlusOutlined />} onClick={() => setCreating(true)}>
              {t('designer.workbench.newResource')}
            </Button>
          }
        />
      </div>
    )
  } else if (!current) {
    body = <EmptyState illustration="list" title={t('designer.workbench.empty')} />
  } else {
    const designable = isDesignable(current.kind) && current.errors.length === 0
    const effective = designable ? mode : 'yaml'
    const D = designable ? DESIGNERS[current.kind as DesignableKind] : undefined
    const meta = (current.value.metadata ?? {}) as { name?: string; id?: string; title?: string; description?: string }
    body = (
      <>
        <Space style={{ width: '100%', justifyContent: 'space-between', marginBottom: 8 }} wrap>
          <Space>
            <StatusTag tone="processing">
              {t(`designer.kinds.${current.kind}`, { defaultValue: current.kind })}
            </StatusTag>
            <Typography.Title level={5} style={{ margin: 0 }}>
              {meta.title ?? current.name}
            </Typography.Title>
          </Space>
          <Space>
            <Segmented
              value={effective}
              onChange={(v) => setMode(v as 'visual' | 'yaml')}
              options={[
                { value: 'visual', label: t('designer.workbench.visual'), disabled: !designable },
                { value: 'yaml', label: 'YAML' },
              ]}
            />
            {current.kind !== 'Application' && (
              <Popconfirm
                title={t('designer.workbench.confirmRemove')}
                onConfirm={() => {
                  if (run(() => removeResource(latest.current, current.index))) setSel(undefined)
                }}
              >
                <Button size="small" danger icon={<DeleteOutlined />}>
                  {t('designer.common.delete')}
                </Button>
              </Popconfirm>
            )}
          </Space>
        </Space>
        {current.errors.length > 0 && (
          <Alert
            type="error"
            showIcon
            style={{ marginBottom: 8 }}
            title={t('designer.workbench.yamlError')}
            description={current.errors.join('\n')}
          />
        )}
        {effective === 'visual' && D ? (
          <>
            <Card size="small" style={{ marginBottom: 12 }}>
              <Space wrap align="start">
                <TextField
                  label={t('designer.workbench.title')}
                  value={meta.title}
                  onCommit={(v) => editOf(current.index)((d) => setMetadata(d, 'title', v))}
                />
                <div style={{ minWidth: 360 }}>
                  <TextField
                    label={t('designer.workbench.description')}
                    value={meta.description}
                    help={t('designer.workbench.descriptionHelp')}
                    onCommit={(v) => editOf(current.index)((d) => setMetadata(d, 'description', v))}
                  />
                </div>
              </Space>
              {/* 程序名与稳定 ID 是技术信息：收在默认折叠的 "高级" 中 */}
              <Collapse
                ghost
                size="small"
                items={[
                  {
                    key: 'advanced',
                    label: t('designer.workbench.advanced'),
                    children: (
                      <Space wrap align="start">
                        <TextField
                          label={t('designer.workbench.name')}
                          code
                          value={current.name}
                          help={t('designer.workbench.renameHelp')}
                          onCommit={(v) => {
                            const err = checkName(NAME_KIND[current.kind] ?? 'resource', v)
                            if (err) return void message.error(t(`designer.name.${err}`))
                            if (resources.some((r) => r.kind === current.kind && r.name === v)) {
                              return void message.error(t('designer.workbench.exists', { name: v }))
                            }
                            if (editOf(current.index)((d) => renameResource(d, v)))
                              setSel({ kind: current.kind, name: v, index: current.index })
                          }}
                        />
                        {meta.id && (
                          <Typography.Text type="secondary" copyable={{ text: meta.id }}>
                            {t('designer.workbench.stableId')}: <Typography.Text code>{meta.id}</Typography.Text>
                          </Typography.Text>
                        )}
                      </Space>
                    ),
                  },
                ]}
              />
            </Card>
            <D
              key={`${current.kind}/${current.index}`}
              resource={current as never}
              resources={resources}
              edit={editOf(current.index)}
              editSource={(fn) => run(() => fn(latest.current))}
              onManualRefs={setManualRefs}
              diagnostics={diagnostics}
              onOpen={open}
            />
          </>
        ) : (
          <DslEditor
            path={`${app}/${current.kind.toLowerCase()}s/${current.index}.yaml`}
            value={resourceText(source, current.index)}
            onChange={(v) => apply(replaceResourceText(latest.current, current.index, v))}
            kindSchemas={kindSchemas}
            errors={diagnosticsOf(diagnostics, current.kind, current.name)}
            height="65vh"
            theme={scheme}
            {...(reveal ? { revealLine: reveal } : {})}
          />
        )}
      </>
    )
  }

  return (
    <Layout style={{ background: 'transparent' }} data-testid="modeling-workbench">
      <Layout.Sider
        width={240}
        theme="light"
        style={{ borderRight: '1px solid var(--zk-color-split, rgba(5,5,5,0.06))', paddingRight: 8 }}
      >
        <Button
          block
          type="dashed"
          icon={<PlusOutlined />}
          style={{ marginBottom: 8 }}
          onClick={() => setCreating(true)}
        >
          {t('designer.workbench.newResource')}
        </Button>
        <Menu
          mode="inline"
          selectedKeys={[selectedKey]}
          items={menuItems}
          onClick={({ key }) => {
            if (key === 'relations') return setSel('relations')
            const r = resources.find((x) => `${x.kind}/${x.name}#${x.index}` === key)
            if (r) select(r)
          }}
        />
      </Layout.Sider>
      {/* 不用 Layout.Content：它渲染为 <main>，而本组件位于外壳的 main 内（一个页面只能有一个 main 地标） */}
      <div data-zk="modeling-content" style={{ flex: 'auto', paddingLeft: 16, minWidth: 0 }}>
        {toolbar && <div style={{ marginBottom: 12 }}>{toolbar}</div>}
        <ManualRefsList refs={manualRefs} onLocate={locate} onClose={() => setManualRefs([])} />
        {global.map((d) => (
          <Alert
            key={`${d.code}:${d.message}`}
            type={d.severity === 'error' ? 'error' : 'warning'}
            showIcon
            title={d.message}
            style={{ marginBottom: 8 }}
          />
        ))}
        {body}
      </div>
      <NewResourceModal
        open={creating}
        kinds={creatable}
        resources={resources}
        onCancel={() => setCreating(false)}
        onCreate={(kind, input) => {
          let name = ''
          const ok = run(() => {
            const r = createResource(latest.current, kind, input)
            name = r.name
            return r.text
          })
          if (ok) {
            setCreating(false)
            const created = listResources(latest.current).find((r) => r.kind === kind && r.name === name)
            if (created) select(created)
          }
          return ok
        }}
      />
    </Layout>
  )
}
