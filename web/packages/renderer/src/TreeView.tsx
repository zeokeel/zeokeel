// View(tree)（规格第 12.3.2 节，ADR-088）：自引用上级字段的层级列表，按层懒加载，展开 / 折叠，
// WAI-ARIA treegrid 键盘操作（上下移动、右展开、左折叠或回到上级、回车打开）。

import { useTranslation } from '@zeokeel/i18n'
import { cssVar, EmptyState, errorText, hairline, tokens } from '@zeokeel/ui'
import { Alert, Button, Skeleton } from 'antd'
import { type KeyboardEvent, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useApiClient } from './context.tsx'
import { capabilityId, type QueryResult, queryArgs } from './data.ts'
import { formatValue } from './format.ts'
import { useLabeledRows } from './hooks.ts'
import { objectSchema } from './loaders.ts'
import type { UiManifest, ViewDef } from './manifest.ts'
import { fieldsOf } from './schema.ts'
import {
  autoExpand,
  childCountArgs,
  childCounts,
  levelQuery,
  type TreeKeyAction,
  type TreeRow,
  type TreeSpec,
  treeKeyAction,
  visibleTreeRows,
} from './tree.ts'
import { useFormatOptions } from './useFormat.ts'

type Rec = Record<string, unknown>

interface TreeState {
  levels: Map<string | undefined, Rec[]>
  counts: Map<string, number>
  expanded: Set<string>
  cursors: Map<string | undefined, string>
}

const empty = (): TreeState => ({ levels: new Map(), counts: new Map(), expanded: new Set(), cursors: new Map() })

function Chevron({ open }: { open: boolean }) {
  return (
    <svg
      width="12"
      height="12"
      viewBox="0 0 12 12"
      aria-hidden
      style={{ transform: open ? 'rotate(90deg)' : undefined, transition: `transform ${tokens.motion.fast}ms` }}
    >
      <path d="M4 2.5 L7.5 6 L4 9.5" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
    </svg>
  )
}

/** TreeViewContainer：按层懒加载一个 View(tree)。 */
export function TreeViewContainer({
  app,
  view,
  m,
  caps,
  onOpen,
}: {
  app: string
  view: ViewDef
  m: UiManifest
  caps?: ReadonlySet<string> | undefined
  onOpen?: ((id: string) => void) | undefined
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const fmt = useFormatOptions()
  const object = view.spec.object
  const schema = objectSchema(m, object)
  const spec = view.spec.tree as TreeSpec
  const titleField = spec.titleField ?? m.objects[object]?.titleField ?? 'id'
  const all = useMemo(() => fieldsOf(schema), [schema])
  const columns = useMemo(
    () => (spec.columns ?? []).map((n) => all.find((f) => f.name === n)).filter((f) => !!f),
    [spec.columns, all],
  )
  const fields = useMemo(
    () => [...new Set([titleField, ...columns.map((c) => c.name)].filter((f) => f !== 'id'))],
    [titleField, columns],
  )
  const canCount = !caps || caps.has(capabilityId(app, object, 'aggregate'))
  const [state, setState] = useState<TreeState>(empty)
  const [error, setError] = useState<unknown>(null)
  const [focus, setFocus] = useState<string | undefined>()
  const loading = useRef(new Set<string | undefined>())
  const depthOf = useRef(new Map<string | undefined, number>([[undefined, -1]]))
  const refs = useRef(new Map<string, HTMLTableRowElement>())

  const load = useCallback(
    async (parent: string | undefined, cursor?: string) => {
      if (loading.current.has(parent) && !cursor) return
      loading.current.add(parent)
      try {
        const q = levelQuery({ ...spec, titleField }, parent, view.spec.filter, fields)
        const r = await client.call<QueryResult>(
          capabilityId(app, object, 'query'),
          queryArgs({
            fields: q.fields,
            filter: q.filter,
            sort: q.sort,
            limit: q.limit,
            ...(schema.properties?.[titleField]?.['x-zeokeel-ref'] ? { expand: [titleField] } : {}),
            ...(cursor ? { cursor } : {}),
          }),
        )
        const ids = r.items.map((x) => String(x.id))
        let counts = new Map<string, number>()
        if (ids.length > 0) {
          if (canCount) {
            const agg = await client.call<{ items: Rec[] }>(
              capabilityId(app, object, 'aggregate'),
              childCountArgs(spec.parentField, ids),
            )
            counts = childCounts(agg.items, spec.parentField)
          } else {
            // 无法统计时都显示展开箭头，展开后没有子节点再隐藏
            counts = new Map(ids.map((id) => [id, 1]))
          }
        }
        const depth = (depthOf.current.get(parent) ?? -1) + 1
        for (const id of ids) depthOf.current.set(id, depth)
        const auto = cursor ? new Set<string>() : autoExpand(ids, counts, depth, spec.expandDepth ?? 0)
        setState((s) => {
          const levels = new Map(s.levels)
          levels.set(parent, [...(cursor ? (s.levels.get(parent) ?? []) : []), ...r.items])
          const c = new Map(s.counts)
          for (const id of ids) c.set(id, counts.get(id) ?? 0)
          // 展开后发现没有子节点：去掉父节点的展开箭头
          if (parent !== undefined && !cursor && ids.length === 0) c.set(parent, 0)
          const cursors = new Map(s.cursors)
          if (r.hasMore && r.nextCursor) cursors.set(parent, r.nextCursor)
          else cursors.delete(parent)
          return { levels, counts: c, expanded: new Set([...s.expanded, ...auto]), cursors }
        })
        for (const id of auto) void load(id)
      } catch (e) {
        setError(e)
      } finally {
        loading.current.delete(parent)
      }
    },
    [app, object, client, spec, titleField, fields, view.spec.filter, schema, canCount],
  )

  useEffect(() => {
    setState(empty())
    setError(null)
    loading.current.clear()
    depthOf.current = new Map([[undefined, -1]])
    void load(undefined)
  }, [load])

  const flatRecords = useMemo(() => [...state.levels.values()].flat(), [state.levels])
  const labeled = useLabeledRows(flatRecords, schema)
  const byId = useMemo(() => new Map(labeled.map((r) => [String(r.id), r])), [labeled])
  const rows = visibleTreeRows(
    new Map([...state.levels].map(([k, v]) => [k, v.map((x) => ({ id: String(x.id) }))])),
    state.counts,
    state.expanded,
    new Set(state.cursors.keys()),
  )
  const titleMeta = all.find((f) => f.name === titleField)
  const titleOf = (r: Rec | undefined, id: string) => {
    const v = r?.[titleField]
    if (v === undefined || v === null || v === '') return id
    if (titleMeta) return formatValue(titleMeta, v, fmt) || id
    return String(v)
  }

  const toggle = (id: string) => {
    const open = state.expanded.has(id)
    setState((s) => {
      const expanded = new Set(s.expanded)
      if (open) expanded.delete(id)
      else expanded.add(id)
      return { ...s, expanded }
    })
    if (!open && !state.levels.has(id)) void load(id)
  }
  const nodes = rows.filter((r): r is Extract<TreeRow, { kind: 'node' }> => r.kind === 'node')
  const focusRow = (id: string | undefined) => {
    if (!id) return
    setFocus(id)
    refs.current.get(id)?.focus()
  }
  const act = (a: TreeKeyAction, row: Extract<TreeRow, { kind: 'node' }>) => {
    const i = nodes.findIndex((n) => n.id === row.id)
    switch (a) {
      case 'expand':
      case 'collapse':
        toggle(row.id)
        break
      case 'first-child':
        focusRow(nodes[i + 1]?.parent === row.id ? nodes[i + 1]?.id : undefined)
        break
      case 'parent':
        focusRow(row.parent)
        break
      case 'next':
        focusRow(nodes[i + 1]?.id)
        break
      case 'prev':
        focusRow(nodes[i - 1]?.id)
        break
      case 'open':
        onOpen?.(row.id)
        break
    }
  }
  const onKey = (e: KeyboardEvent<HTMLTableRowElement>, row: Extract<TreeRow, { kind: 'node' }>) => {
    const a = treeKeyAction(e.key, row)
    if (!a) return
    e.preventDefault()
    act(a, row)
  }

  if (error) return <Alert type="error" showIcon title={errorText(t, error)} />
  if (!state.levels.has(undefined)) return <Skeleton active paragraph={{ rows: 6 }} />
  if (rows.length === 0)
    return <EmptyState illustration="list" title={t('tree.empty')} description={t('tree.emptyHint')} />
  const current = focus && nodes.some((n) => n.id === focus) ? focus : nodes[0]?.id
  const cell = {
    padding: `${tokens.space[2]}px ${tokens.space[3]}px`,
    borderBottom: hairline(cssVar('color.split')),
    fontSize: tokens.font.size.base,
    lineHeight: `${tokens.font.lineHeight.base}px`,
    verticalAlign: 'middle' as const,
  }
  const headCell = {
    ...cell,
    background: cssVar('color.bgSider'),
    color: cssVar('color.textSecondary'),
    fontWeight: tokens.font.weight.medium,
    textAlign: 'left' as const,
    position: 'sticky' as const,
    top: 0,
    zIndex: 1,
  }
  return (
    <div
      style={{
        border: hairline(cssVar('color.border')),
        borderRadius: tokens.radius.card,
        background: cssVar('color.bgContainer'),
        overflow: 'auto',
        maxHeight: '72vh',
      }}
    >
      <table
        // biome-ignore lint/a11y/noNoninteractiveElementToInteractiveRole: WAI-ARIA treegrid 模式就是带层级的表格
        role="treegrid"
        aria-label={view.title ?? object}
        style={{ width: '100%', borderCollapse: 'separate', borderSpacing: 0 }}
      >
        <thead>
          <tr>
            <th scope="col" style={headCell}>
              {titleMeta?.title ?? t('tree.name')}
            </th>
            {columns.map((c) => (
              <th key={c.name} scope="col" style={headCell}>
                {c.title}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((row) => {
            const indent = row.depth * tokens.space[5]
            if (row.kind !== 'node') {
              return (
                <tr key={row.id} data-tree-aux={row.kind}>
                  <td colSpan={columns.length + 1} style={{ ...cell, paddingLeft: tokens.space[3] + indent + 20 }}>
                    {row.kind === 'loading' ? (
                      <span style={{ color: cssVar('color.textTertiary') }}>{t('tree.loading')}</span>
                    ) : (
                      <Button
                        size="small"
                        type="link"
                        style={{ padding: 0 }}
                        onClick={() => void load(row.parent, state.cursors.get(row.parent))}
                      >
                        {t('tree.loadMore')}
                      </Button>
                    )}
                  </td>
                </tr>
              )
            }
            const r = byId.get(row.id)
            const title = titleOf(r, row.id)
            const n = state.counts.get(row.id) ?? 0
            return (
              <tr
                key={row.id}
                ref={(el) => {
                  if (el) refs.current.set(row.id, el)
                  else refs.current.delete(row.id)
                }}
                data-tree-node={row.id}
                aria-level={row.depth + 1}
                aria-posinset={row.posInSet}
                aria-setsize={row.setSize}
                {...(row.expandable ? { 'aria-expanded': row.expanded } : {})}
                tabIndex={row.id === current ? 0 : -1}
                onFocus={() => setFocus(row.id)}
                onKeyDown={(e) => onKey(e, row)}
                style={{ outlineOffset: -2 }}
              >
                <td style={{ ...cell, paddingLeft: tokens.space[3] + indent }}>
                  <span style={{ display: 'flex', alignItems: 'center', gap: tokens.space[1], minWidth: 0 }}>
                    {row.expandable ? (
                      <button
                        type="button"
                        tabIndex={-1}
                        data-tree-toggle={row.id}
                        aria-label={row.expanded ? t('tree.collapse', { title }) : t('tree.expand', { title })}
                        onClick={() => toggle(row.id)}
                        style={{
                          display: 'inline-flex',
                          alignItems: 'center',
                          justifyContent: 'center',
                          width: 20,
                          height: 20,
                          border: 0,
                          padding: 0,
                          borderRadius: tokens.radius.tag,
                          background: 'transparent',
                          color: cssVar('color.textSecondary'),
                          cursor: 'pointer',
                        }}
                      >
                        <Chevron open={row.expanded} />
                      </button>
                    ) : (
                      <span style={{ display: 'inline-block', flex: 'none', width: 20, height: 20 }} aria-hidden />
                    )}
                    <Button
                      type="link"
                      size="small"
                      tabIndex={-1}
                      style={{ padding: 0, height: 'auto', color: cssVar('color.text') }}
                      onClick={() => onOpen?.(row.id)}
                    >
                      {title}
                    </Button>
                    {row.expandable && n > 0 && (
                      <span style={{ color: cssVar('color.textTertiary'), fontSize: tokens.font.size.xs }}>
                        {t('tree.children', { count: n })}
                      </span>
                    )}
                  </span>
                </td>
                {columns.map((c) => (
                  <td key={c.name} style={{ ...cell, color: cssVar('color.textSecondary') }}>
                    {r ? formatValue(c, r[c.name], fmt) : ''}
                  </td>
                ))}
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}
