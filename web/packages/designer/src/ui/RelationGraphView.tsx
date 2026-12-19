// 对象关系图：节点 = 对象，边 = ref / multiref 字段（子 → 父）与反向关系。连线在源对象中新建指向目标对象的 ref 字段。
import { Typography } from 'antd'
import { useState } from 'react'
import { readLayout, withLayout } from '../layout.ts'
import { layered, relationEdgeLabel, relationGraph, type XY } from '../relations.ts'
import type { ResourceEntry } from '../source.ts'
import { FlowCanvas, type Selection } from './FlowCanvas.tsx'
import { useT } from './i18n.ts'

export interface RelationGraphViewProps {
  resources: readonly ResourceEntry[]
  onOpen?: (kind: string, name: string) => void
  /** 在 source 对象中新建指向 target 的 ref 字段。 */
  onAddRef?: (source: string, target: string) => void
  /** 拖动对象节点结束：位置写入该对象的 layout 注解（图 relations，节点 self）。 */
  onMoved?: (object: string, position: XY) => void
}

// 被引用方在左、引用方在右（横向分层）：连线从引用方左侧出发，进入被引用方右侧
const RELATION_HANDLES = { source: 'left', target: 'right' } as const

export function RelationGraphView({ resources, onOpen, onAddRef, onMoved }: RelationGraphViewProps) {
  const t = useT()
  const [sel, setSel] = useState<Selection>()
  const g = relationGraph(resources)
  const saved: Record<string, XY> = {}
  for (const r of resources) {
    const p = r.kind === 'Object' ? readLayout(r.value, 'relations').self : undefined
    if (p) saved[r.name] = p
  }
  const pos = withLayout(
    layered(
      g.nodes.map((n) => n.id),
      g.edges.map((e) => [e.target, e.source] as const),
      undefined,
      { balanced: true },
    ),
    saved,
  )
  const selEdge = sel?.type === 'edge' ? g.edges.find((e) => e.id === sel.id) : undefined
  return (
    <div data-testid="relation-graph">
      <FlowCanvas
        ariaLabel={t('designer.relations.canvas')}
        height={560}
        handles={RELATION_HANDLES}
        nodes={g.nodes.map((n) => ({
          id: n.id,
          label: (
            <span>
              {n.title}
              <br />
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {n.missing ? t('designer.relations.missing') : t('designer.relations.fields', { count: n.fields })}
              </Typography.Text>
            </span>
          ),
          position: pos[n.id] ?? { x: 0, y: 0 },
          style: n.missing ? { borderStyle: 'dashed', color: 'var(--zk-color-text-tertiary, #8c8c8c)' } : undefined,
          // 只读（没有 onAddRef，例如向导预览）时不显示可拖线的连接点
          connectable: !!onAddRef && !n.missing,
        }))}
        edges={g.edges.map((e) => ({
          id: e.id,
          source: e.source,
          target: e.target,
          label: relationEdgeLabel(e, (k, o) => t(k, { defaultValue: o?.defaultValue ?? k })),
          dashed: e.kind === 'relation' || e.crossApp === true,
          ...(e.broken ? { color: '#ff4d4f' } : {}),
        }))}
        selection={sel}
        onSelect={setSel}
        onActivate={(id) => {
          if (!g.nodes.find((n) => n.id === id)?.missing) onOpen?.('Object', id)
        }}
        {...(onAddRef ? { onConnect: onAddRef } : {})}
        onMoved={(id, xy) => {
          if (!g.nodes.find((n) => n.id === id)?.missing) onMoved?.(id, xy)
        }}
      />
      <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginTop: 4 }}>
        {selEdge
          ? t('designer.relations.edgeInfo', {
              source: selEdge.source,
              field: selEdge.field,
              target: selEdge.target,
              inverse: selEdge.inverse ?? '-',
            })
          : t(onAddRef ? 'designer.relations.hint' : 'designer.relations.hintReadOnly')}
      </Typography.Paragraph>
    </div>
  )
}
