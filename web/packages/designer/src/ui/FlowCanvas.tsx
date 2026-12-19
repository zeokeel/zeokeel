// xyflow 画布的通用封装：节点与边由 DSL 推导（唯一状态源是 DSL 文本）；拖动中的位置暂存在本地，拖动结束经 onMoved 写回 DSL 注解。
import '@xyflow/react/dist/style.css'
import {
  Background,
  type Connection,
  Controls,
  type Edge,
  MarkerType,
  type Node,
  type NodeChangeset,
  type Position,
  ReactFlow,
} from '@xyflow/react'
import { useColorScheme } from '@zeokeel/ui'
import { type CSSProperties, type ReactNode, useMemo, useState } from 'react'
import type { XY } from '../relations.ts'

export interface CanvasNode {
  id: string
  label: ReactNode
  position: XY
  style?: CSSProperties
  /** 开始 / 结束等不可连接的节点。 */
  connectable?: boolean
}

export interface CanvasEdge {
  id: string
  source: string
  target: string
  label?: string
  dashed?: boolean
  color?: string
}

export type Selection = { type: 'node' | 'edge'; id: string } | undefined

export interface FlowCanvasProps {
  nodes: readonly CanvasNode[]
  edges: readonly CanvasEdge[]
  selection?: Selection
  onSelect?: (s: Selection) => void
  /** 给出时允许连线（例如新建流转、设置 then）。 */
  onConnect?: (source: string, target: string) => void
  /** 双击节点（例如打开对应资源）。 */
  onActivate?: (id: string) => void
  /** 拖动节点结束（用于持久化位置）。 */
  onMoved?: (id: string, position: XY) => void
  height?: number | string
  /** 画布的可访问名称。 */
  ariaLabel: string
  /** 连线进出节点的位置；省略为上进下出。横向分层的图（关系图）用左右两侧，避免连线绕到节点上下方。 */
  handles?: Handles
}

/** 连线的起点（source）与终点（target）所在的节点边。 */
export interface Handles {
  source: `${Position}`
  target: `${Position}`
}

const NODE_STYLE: CSSProperties = {
  padding: '10px 14px',
  borderRadius: 8,
  border: '1px solid var(--zk-color-text-tertiary, #8c8c8c)',
  background: 'var(--zk-color-bg-container, #fff)',
  color: 'var(--zk-color-text, rgba(0,0,0,0.88))',
  fontSize: 14,
  lineHeight: 1.4,
  minWidth: 160,
}

// 自适应缩放不小于 0.75：节点少时不放大到失真，节点多时保持可读（可平移查看）
const FIT_VIEW = { padding: 0.2, minZoom: 0.75, maxZoom: 1.25 } as const
// xyflow 为 MIT 许可，允许隐藏右下角的 "React Flow" 署名（第 2 章依赖表）
const PRO_OPTIONS = { hideAttribution: true } as const

// 连线标签：底色与文字走主题变量（暗色下不出现白底黑字）
const LABEL_STYLE = { fill: 'var(--zk-color-text, rgba(0,0,0,0.88))', fontSize: 12 } as const
const LABEL_BG_STYLE = {
  fill: 'var(--zk-color-bg-elevated, #fff)',
  stroke: 'var(--zk-color-split, rgba(5,5,5,0.06))',
} as const

/** 节点已测得的尺寸（xyflow 的 dimensions 变更）。 */
export type NodeSizes = Readonly<Record<string, { width: number; height: number }>>

/**
 * 画布节点（xyflow Node）：拖动中的位置优先；handles 给出时连线从指定的两侧进出。
 * sizes 为已测得的尺寸：受控模式下每次重建节点数组（例如点选节点）都会丢掉 xyflow 的测量结果，
 * 节点在重新测量前被隐藏（visibility: hidden），双击的第二下会落到画布上（触发缩放而不是打开对象）。
 */
export function flowNodes(
  nodes: readonly CanvasNode[],
  moved: Readonly<Record<string, XY>>,
  selection: Selection,
  connectable: boolean,
  handles?: Handles,
  sizes: NodeSizes = {},
): Node[] {
  return nodes.map((n) => ({
    id: n.id,
    position: moved[n.id] ?? n.position,
    data: { label: n.label },
    style: { ...NODE_STYLE, ...n.style },
    selected: selection?.type === 'node' && selection.id === n.id,
    connectable: n.connectable ?? connectable,
    deletable: false,
    ...(sizes[n.id] ? { measured: sizes[n.id] } : {}),
    ...(handles ? { sourcePosition: handles.source as Position, targetPosition: handles.target as Position } : {}),
  }))
}

/** 画布连线（xyflow Edge）：箭头指向 target，标签带主题底色。 */
export function flowEdges(edges: readonly CanvasEdge[], selection: Selection): Edge[] {
  return edges.map((e) => ({
    id: e.id,
    source: e.source,
    target: e.target,
    label: e.label,
    labelStyle: LABEL_STYLE,
    labelShowBg: true,
    labelBgStyle: LABEL_BG_STYLE,
    labelBgPadding: [6, 3] as [number, number],
    labelBgBorderRadius: 4,
    markerEnd: { type: MarkerType.ArrowClosed, color: e.color },
    style: { stroke: e.color, strokeDasharray: e.dashed ? '5 4' : undefined },
    selected: selection?.type === 'edge' && selection.id === e.id,
    deletable: false,
  }))
}

export function FlowCanvas({
  nodes,
  edges,
  selection,
  onSelect,
  onConnect,
  onActivate,
  onMoved,
  height = 460,
  ariaLabel,
  handles,
}: FlowCanvasProps) {
  const [moved, setMoved] = useState<Record<string, XY>>({})
  const [sizes, setSizes] = useState<Record<string, { width: number; height: number }>>({})
  const scheme = useColorScheme()
  const rfNodes: Node[] = useMemo(
    () => flowNodes(nodes, moved, selection, Boolean(onConnect), handles, sizes),
    [nodes, moved, selection, onConnect, handles, sizes],
  )
  const rfEdges: Edge[] = useMemo(() => flowEdges(edges, selection), [edges, selection])
  const onNodesChange = (changes: NodeChangeset<Node>) => {
    const dims = changes.getByType('dimensions').filter((c) => c.dimensions)
    if (dims.length > 0)
      setSizes((m) => {
        const next = { ...m }
        for (const c of dims) if (c.dimensions) next[c.id] = c.dimensions
        return next
      })
    const pos = changes.getByType('position')
    if (pos.length === 0) return
    setMoved((m) => {
      const next = { ...m }
      for (const c of pos) if (c.position) next[c.id] = c.position
      return next
    })
  }
  return (
    <section
      style={{
        height,
        border: '1px solid var(--zk-color-split, rgba(5,5,5,0.06))',
        borderRadius: 6,
        // 不可连线（只读预览等）时连接点透明：圆点暗示可以拖线，实际不能
        ...(onConnect
          ? {}
          : ({
              '--xy-handle-background-color': 'transparent',
              '--xy-handle-border-color': 'transparent',
            } as CSSProperties)),
      }}
      aria-label={ariaLabel}
    >
      <ReactFlow
        nodes={rfNodes}
        edges={rfEdges}
        onNodesChange={onNodesChange}
        onNodeClick={(_, n) => onSelect?.({ type: 'node', id: n.id })}
        onNodeDoubleClick={(_, n) => onActivate?.(n.id)}
        onNodeDragStop={(_, n) => onMoved?.(n.id, n.position)}
        onEdgeClick={(_, e) => onSelect?.({ type: 'edge', id: e.id })}
        onPaneClick={() => onSelect?.(undefined)}
        onConnect={onConnect ? (c: Connection) => c.source && c.target && onConnect(c.source, c.target) : undefined}
        nodesConnectable={Boolean(onConnect)}
        deleteKeyCode={null}
        fitView
        fitViewOptions={FIT_VIEW}
        minZoom={0.3}
        proOptions={PRO_OPTIONS}
        forceColorMode={scheme}
      >
        <Background />
        <Controls showInteractive={false} />
      </ReactFlow>
    </section>
  )
}
