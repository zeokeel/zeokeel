import { createColumnHelper, tableFeatures, useTable } from '@tanstack/react-table'
import { useTranslation } from '@zeokeel/i18n'
import {
  type StatusColor,
  StatusTag,
  spaClick,
  tokens,
  useZkNavigate,
  ZkFilterIcon,
  ZkSearchIcon,
  ZkSettingIcon,
} from '@zeokeel/ui'
import {
  Button,
  Checkbox,
  Dropdown,
  Input,
  Modal,
  Popover,
  Select,
  Skeleton,
  Space,
  Table,
  Tag,
  Typography,
} from 'antd'
import { type Key, type MouseEvent, type ReactNode, useMemo, useState } from 'react'
import { type FilterOp, type FilterRow, opsFor } from './filter.ts'
import { formatValue } from './format.ts'
import type { StateMachineInfo } from './manifest.ts'
import type { Row } from './ObjectViews.tsx'
import type { FieldMeta, ObjectSchema } from './schema.ts'
import { useFormatOptions } from './useFormat.ts'

export interface SortItem {
  field: string
  dir: 'asc' | 'desc'
}

export interface TableViewProps {
  schema: ObjectSchema
  /** 视图的列（View.table.columns，或自动生成的前 8 个字段）。 */
  columns: readonly FieldMeta[]
  widths?: Readonly<Record<string, number>>
  rows: readonly Row[]
  sort: readonly SortItem[]
  onSortChange: (s: SortItem[]) => void
  /** 列设置：隐藏的列。 */
  hidden: readonly string[]
  onHiddenChange: (h: string[]) => void
  quickFilters?: readonly string[]
  quick?: Readonly<Record<string, unknown>>
  onQuickChange?: (q: Record<string, unknown>) => void
  advanced?: readonly FilterRow[]
  onAdvancedChange?: (rows: FilterRow[]) => void
  /** 可用于高级筛选的字段。 */
  filterFields?: readonly FieldMeta[]
  loading?: boolean
  hasMore?: boolean
  onLoadMore?: () => void
  onOpen?: (row: Row) => void
  /** 状态机：状态字段用 StatusTag 显示（第 12.10.1 节）。 */
  stateMachine?: StateMachineInfo
  /** 记录详情地址：首列渲染为真实链接（可在新标签页打开，第 12.10.4 节 DataTable "首列可点击"）。 */
  rowHref?: (row: Row) => string | undefined
  /** 行操作：最多 2 个可见按钮，其余收入 "更多"（操作列在最右）。 */
  rowActions?: (row: Row) => RowAction[]
  /** 符合条件的记录总数（已知时显示 "共 N 条"）。 */
  total?: number
  /** 没有记录时的空状态（EmptyState）。 */
  empty?: ReactNode
  /** 行选择（首列为选择框，列表的动作按钮对选中的记录执行，ADR-050）。 */
  selection?: { keys: readonly string[]; onChange: (keys: string[]) => void }
  /** 工具栏最前面的内容（保存的视图），与筛选、列设置在同一行（ADR-140）。 */
  toolbarStart?: ReactNode
}

export interface RowAction {
  key: string
  label: ReactNode
  onClick: () => void
  danger?: boolean
}

/** 数字类字段：右对齐、等宽数字（第 12.10.2 节）。 */
const NUMERIC = new Set(['integer', 'decimal', 'money', 'percent'])
export const isNumeric = (f: FieldMeta): boolean => f.type !== undefined && NUMERIC.has(f.type)

const STATUS_NAMES = new Set<StatusColor>(['default', 'blue', 'green', 'orange', 'red', 'purple'])

/** 字段的 x-zeokeel-ui.colors（只接受六种颜色名）。 */
export function statusColors(f: FieldMeta): Record<string, StatusColor> | undefined {
  const ui = f.schema['x-zeokeel-ui']
  const colors = ui && typeof ui === 'object' ? (ui as { colors?: unknown }).colors : undefined
  if (!colors || typeof colors !== 'object') return undefined
  const out: Record<string, StatusColor> = {}
  for (const [k, v] of Object.entries(colors)) if (STATUS_NAMES.has(v as StatusColor)) out[k] = v as StatusColor
  return out
}

/** 状态类字段：状态机字段，或声明了 x-zeokeel-ui.colors 的枚举。 */
export const isStatusField = (f: FieldMeta, sm?: StateMachineInfo): boolean =>
  f.type === 'enum' && (sm?.field === f.name || statusColors(f) !== undefined)

function RowActions({ actions }: { actions: RowAction[] }) {
  const { t } = useTranslation()
  const shown = actions.slice(0, 2)
  const more = actions.slice(2)
  return (
    <Space size={0} onClick={(e) => e.stopPropagation()}>
      {shown.map((a) => (
        <Button key={a.key} type="link" size="small" danger={a.danger} data-row-action={a.key} onClick={a.onClick}>
          {a.label}
        </Button>
      ))}
      {more.length > 0 && (
        <Dropdown
          trigger={['click']}
          menu={{
            items: more.map((a) => ({ key: a.key, label: a.label, danger: a.danger })),
            onClick: ({ key }) => more.find((a) => a.key === key)?.onClick(),
          }}
        >
          <Button type="link" size="small" data-action="row-more">
            {t('runtime.table.more')}
          </Button>
        </Dropdown>
      )}
    </Space>
  )
}

const features = tableFeatures({})
const helper = createColumnHelper<typeof features, Row>()

/** 字段回填中（第 6.11.1 节）：列显示“计算中”，禁用筛选和排序（第 12.3.4 节）。 */
export const isBackfilling = (f: FieldMeta): boolean => f.schema['x-zeokeel-backfilling'] === true

function QuickFilter({ f, value, onChange }: { f: FieldMeta; value: unknown; onChange: (v: unknown) => void }) {
  if (f.options.length > 0) {
    return (
      <Select
        data-quick-filter={f.name}
        aria-label={f.title}
        placeholder={f.title}
        allowClear
        mode="multiple"
        style={{ minWidth: 160 }}
        value={Array.isArray(value) ? (value as string[]) : []}
        options={f.options.map((o) => ({ value: o.value, label: o.title }))}
        onChange={onChange}
      />
    )
  }
  return <QuickText f={f} value={value} onChange={onChange} />
}

/** 文本快捷筛选：带搜索图标的输入框，回车或离开输入框时生效，清空立即生效（不再每个框带一个搜索按钮）。 */
function QuickText({ f, value, onChange }: { f: FieldMeta; value: unknown; onChange: (v: unknown) => void }) {
  const [text, setText] = useState(typeof value === 'string' ? value : '')
  const commit = (v: string) => {
    if (v !== (typeof value === 'string' ? value : '')) onChange(v)
  }
  return (
    <Input
      data-quick-filter={f.name}
      aria-label={f.title}
      placeholder={f.title}
      allowClear
      style={{ width: 180 }}
      suffix={<ZkSearchIcon style={{ color: 'var(--zk-color-text-tertiary)' }} aria-hidden="true" />}
      value={text}
      onChange={(e) => {
        setText(e.target.value)
        if (e.target.value === '') onChange('')
      }}
      onPressEnter={() => commit(text)}
      onBlur={() => commit(text)}
    />
  )
}

/** 字段的默认筛选条件：文本类用 "包含"，其他用该字段的第一个操作符。 */
function defaultOp(f: FieldMeta): FilterOp {
  const ops = opsFor(f)
  return ops.includes('contains') ? 'contains' : (ops[0] ?? 'eq')
}

/** 高级筛选打开时的草稿：已有条件时沿用；没有时默认带一条（第一个可筛选的字段），不出现只有一个 "+" 的空弹窗。 */
export function initialFilterDraft(rows: readonly FilterRow[], usable: readonly FieldMeta[]): FilterRow[] {
  if (rows.length > 0) return [...rows]
  const first = usable[0]
  return first ? [{ field: first.name, op: defaultOp(first), value: undefined }] : []
}

function AdvancedFilter({
  fields,
  rows,
  onChange,
}: {
  fields: readonly FieldMeta[]
  rows: readonly FilterRow[]
  onChange: (rows: FilterRow[]) => void
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [draft, setDraft] = useState<FilterRow[]>([...rows])
  const usable = fields.filter((f) => !isBackfilling(f))
  const update = (i: number, r: Partial<FilterRow>) => setDraft((d) => d.map((x, j) => (j === i ? { ...x, ...r } : x)))
  return (
    <>
      {/* 窄屏只显示图标（文字随 zk-hide-narrow 隐藏，按钮名仍是 "高级筛选"），与视图选择留在同一行（ADR-480） */}
      <Button
        data-action="advanced-filter"
        aria-label={t('view.advancedFilter')}
        icon={<ZkFilterIcon />}
        onClick={() => {
          setDraft(initialFilterDraft(rows, usable))
          setOpen(true)
        }}
      >
        <span className="zk-hide-narrow">{t('view.advancedFilter')}</span>
        {rows.length > 0 && <Tag style={{ marginInlineStart: 4 }}>{rows.length}</Tag>}
      </Button>
      <Modal
        open={open}
        title={t('view.advancedFilter')}
        onCancel={() => setOpen(false)}
        onOk={() => {
          onChange(draft)
          setOpen(false)
        }}
        okText={t('view.applyFilter')}
        footer={(_, { OkBtn, CancelBtn }) => (
          <>
            <Button onClick={() => setDraft([])}>{t('view.resetFilter')}</Button>
            <CancelBtn />
            <OkBtn />
          </>
        )}
      >
        <Space orientation="vertical" style={{ width: '100%' }}>
          {draft.map((r, i) => {
            const f = usable.find((x) => x.name === r.field)
            const ops = f ? opsFor(f) : []
            return (
              // biome-ignore lint/suspicious/noArrayIndexKey: 条件行没有稳定 ID
              <Space key={i} wrap>
                <Select
                  aria-label={t('view.filter')}
                  style={{ width: 160 }}
                  value={r.field}
                  options={usable.map((x) => ({ value: x.name, label: x.title }))}
                  onChange={(field) => {
                    const nf = usable.find((x) => x.name === field)
                    update(i, { field, op: nf ? defaultOp(nf) : 'eq', value: undefined })
                  }}
                />
                <Select<FilterOp>
                  style={{ width: 120 }}
                  value={r.op}
                  options={ops.map((o) => ({ value: o, label: t(`view.op.${o}`) }))}
                  onChange={(op) => update(i, { op })}
                />
                {r.op !== 'is_null' &&
                  (f && f.options.length > 0 ? (
                    <Select
                      style={{ width: 200 }}
                      mode={['in', 'nin', 'has_any', 'has_all'].includes(r.op) ? 'multiple' : undefined}
                      value={r.value as string | string[] | undefined}
                      options={f.options.map((o) => ({ value: o.value, label: o.title }))}
                      onChange={(value) => update(i, { value })}
                    />
                  ) : (
                    <Input
                      style={{ width: 200 }}
                      value={typeof r.value === 'string' ? r.value : ''}
                      onChange={(e) =>
                        update(i, {
                          value:
                            f?.type === 'integer' || f?.type === 'percent'
                              ? e.target.value === ''
                                ? undefined
                                : Number(e.target.value)
                              : e.target.value,
                        })
                      }
                    />
                  ))}
                <Button type="text" onClick={() => setDraft((d) => d.filter((_, j) => j !== i))}>
                  ×
                </Button>
              </Space>
            )
          })}
          <Button
            type="dashed"
            onClick={() => {
              const first = usable[0]
              if (first) setDraft((d) => [...d, { field: first.name, op: defaultOp(first), value: undefined }])
            }}
          >
            {t('view.addCondition')}
          </Button>
        </Space>
      </Modal>
    </>
  )
}

/** View(table)：TanStack Table 9 管行列模型，antd 6 Table 呈现；筛选、排序、列设置、keyset 分页（第 12.3.2 节）。 */
export function TableView(p: TableViewProps) {
  const { t } = useTranslation()
  const fmt = useFormatOptions()
  const visible = useMemo(() => p.columns.filter((c) => !p.hidden.includes(c.name)), [p.columns, p.hidden])
  const columns = useMemo(
    () => helper.columns(visible.map((f) => helper.accessor((r) => r[f.name], { id: f.name, header: f.title }))),
    [visible],
  )
  const data = useMemo(() => [...p.rows], [p.rows])
  const table = useTable({ features, columns, data, getRowId: (r, i) => (typeof r.id === 'string' ? r.id : String(i)) })
  const byName = new Map(visible.map((f) => [f.name, f]))
  const tableRows = table.getRowModel().rows
  const navigate = useZkNavigate()
  const nf = new Intl.NumberFormat(fmt.locale)
  const spa = (to: string) => spaClick(navigate, to)

  // 首次加载：表格位置显示骨架，工具栏保留（保存的视图、筛选输入不因重新查询而重置）
  const firstLoad = p.loading && p.rows.length === 0

  const leaf = table.getAllLeafColumns()
  const antdColumns: Array<Record<string, unknown>> = leaf.map((c, i) => {
    const f = byName.get(c.id)
    const backfilling = f ? isBackfilling(f) : false
    const sorted = p.sort.find((s) => s.field === c.id)
    const numeric = f ? isNumeric(f) : false
    const status = f ? isStatusField(f, p.stateMachine) : false
    return {
      key: c.id,
      dataIndex: c.id,
      title: backfilling ? `${f?.title ?? c.id}（${t('view.computing')}）` : (f?.title ?? c.id),
      width: p.widths?.[c.id],
      ...(numeric ? { align: 'right' as const } : {}),
      sorter: !backfilling,
      sortOrder: sorted ? (sorted.dir === 'desc' ? ('descend' as const) : ('ascend' as const)) : null,
      render: (_: unknown, row: (typeof tableRows)[number]) => {
        if (!f) return ''
        if (backfilling) return t('view.computing')
        const v = row.getValue(c.id)
        const text = formatValue(f, v, fmt)
        if (status && typeof v === 'string' && v !== '') {
          const colors = statusColors(f)
          return (
            <StatusTag
              value={v}
              label={text}
              {...(colors ? { colors } : {})}
              {...(p.stateMachine && p.stateMachine.field === f.name ? { stateMachine: p.stateMachine } : {})}
            />
          )
        }
        if (numeric) return <span style={{ fontVariantNumeric: 'tabular-nums' }}>{text}</span>
        // 首列：记录标题，真实链接（可在新标签页打开），单击时单页导航
        const href = i === 0 ? p.rowHref?.(row.original) : undefined
        if (href) {
          return (
            <a
              href={href}
              data-row-link
              onClick={(e) => {
                e.stopPropagation()
                spa(href)(e)
              }}
            >
              {text || '—'}
            </a>
          )
        }
        return text
      },
    }
  })
  if (p.rowActions) {
    const actionsFor = p.rowActions
    antdColumns.push({
      key: '__actions',
      title: t('view.actions'),
      // 固定列始终带左侧分隔阴影（不只在滚动时），前一列表头不会像被压住（ADR-140）
      className: 'zk-col-actions',
      // 固定宽度：表格不满宽时多余宽度分给数据列，而不是把操作列拉宽
      width: 140,
      fixed: 'right' as const,
      align: 'right' as const,
      render: (_: unknown, row: (typeof tableRows)[number]) => <RowActions actions={actionsFor(row.original)} />,
    })
  }

  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      {/* 工具栏一行（ADR-140）：保存的视图在前，快捷筛选居中，高级筛选与列设置靠右；放不下时整体换行 */}
      <div
        data-zk="table-toolbar"
        style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: tokens.space[2], width: '100%' }}
      >
        {p.toolbarStart}
        {(p.quickFilters ?? []).map((name) => {
          const f = p.columns.find((x) => x.name === name) ?? p.filterFields?.find((x) => x.name === name)
          if (!f || isBackfilling(f)) return null
          return (
            <QuickFilter
              key={name}
              f={f}
              value={p.quick?.[name]}
              onChange={(v) => p.onQuickChange?.({ ...p.quick, [name]: v })}
            />
          )
        })}
        <Space size={tokens.space[2]} style={{ marginInlineStart: 'auto' }}>
          {p.onAdvancedChange && (
            <AdvancedFilter
              fields={p.filterFields ?? p.columns}
              rows={p.advanced ?? []}
              onChange={p.onAdvancedChange}
            />
          )}
          {!p.onAdvancedChange && p.quickFilters && (
            <Button
              data-action="advanced-filter"
              aria-label={t('view.advancedFilter')}
              icon={<ZkFilterIcon />}
              disabled
            >
              <span className="zk-hide-narrow">{t('view.advancedFilter')}</span>
            </Button>
          )}
          <Popover
            trigger="click"
            placement="bottomRight"
            content={
              <Checkbox.Group
                style={{ display: 'flex', flexDirection: 'column' }}
                value={p.columns.filter((c) => !p.hidden.includes(c.name)).map((c) => c.name)}
                options={p.columns.map((c) => ({ value: c.name, label: c.title }))}
                onChange={(v) => p.onHiddenChange(p.columns.map((c) => c.name).filter((n) => !v.includes(n)))}
              />
            }
          >
            <Button data-action="columns" aria-label={t('view.columns')} icon={<ZkSettingIcon />}>
              <span className="zk-hide-narrow">{t('view.columns')}</span>
            </Button>
          </Popover>
        </Space>
      </div>
      {firstLoad ? (
        <Skeleton active paragraph={{ rows: 6 }} />
      ) : (
        <Table
          size="middle"
          rowKey={(r) => r.id}
          columns={antdColumns}
          dataSource={tableRows}
          pagination={false}
          loading={p.loading}
          virtual={tableRows.length > 200}
          scroll={tableRows.length > 200 ? { y: 640, x: 'max-content' } : { x: 'max-content' }}
          locale={p.empty ? { emptyText: p.empty } : {}}
          showSorterTooltip={false}
          onChange={(_pg, _f, sorter) => {
            const s = Array.isArray(sorter) ? sorter[0] : sorter
            const field = typeof s?.columnKey === 'string' ? s.columnKey : undefined
            p.onSortChange(field && s?.order ? [{ field, dir: s.order === 'descend' ? 'desc' : 'asc' }] : [])
          }}
          {...(p.selection
            ? {
                rowSelection: {
                  selectedRowKeys: [...p.selection.keys],
                  onChange: (keys: Key[]) => p.selection?.onChange(keys.map(String)),
                  columnWidth: 48,
                },
              }
            : {})}
          onRow={(r) => ({
            onClick: p.onOpen
              ? (e: MouseEvent) => {
                  // 点击选择框不打开记录
                  if ((e.target as HTMLElement).closest?.('.ant-table-selection-column')) return
                  p.onOpen?.(r.original)
                }
              : undefined,
            style: p.onOpen ? { cursor: 'pointer' } : undefined,
          })}
        />
      )}
      {(p.rows.length > 0 || p.hasMore) && (
        <Space style={{ width: '100%', justifyContent: 'space-between' }}>
          <Typography.Text type="secondary" data-table-total style={{ fontVariantNumeric: 'tabular-nums' }}>
            {p.total !== undefined
              ? t('runtime.table.total', { count: p.total, formatted: nf.format(p.total) })
              : p.hasMore
                ? t('runtime.table.loaded', { count: p.rows.length, formatted: nf.format(p.rows.length) })
                : t('runtime.table.total', { count: p.rows.length, formatted: nf.format(p.rows.length) })}
          </Typography.Text>
          {p.hasMore && (
            <Button data-action="load-more" onClick={p.onLoadMore} loading={p.loading}>
              {t('common.loadMore')}
            </Button>
          )}
        </Space>
      )}
    </Space>
  )
}
