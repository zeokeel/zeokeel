import { useMemo } from 'react'
import { collapseDiff, lineDiff } from './diff.ts'

const COLORS = {
  add: { background: 'rgba(82, 196, 26, 0.12)' },
  del: { background: 'rgba(255, 77, 79, 0.12)' },
  equal: {},
} as const

const SIGN = { add: '+', del: '-', equal: ' ' } as const

/** 资源 YAML 的逐行差异（统一格式）。内容按纯文本显示。 */
export function DiffView({ before, after, context = 3 }: { before?: string; after?: string; context?: number }) {
  const rows = useMemo(() => collapseDiff(lineDiff(before, after), context), [before, after, context])
  return (
    <pre
      style={{
        margin: 0,
        maxHeight: 360,
        overflow: 'auto',
        fontSize: 12,
        lineHeight: 1.5,
        fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
      }}
    >
      {rows.map((r, i) =>
        r.op === 'skip' ? (
          // biome-ignore lint/suspicious/noArrayIndexKey: 差异行没有稳定 ID，顺序固定
          <div key={i} data-op="skip" style={{ opacity: 0.6 }}>
            {`⋯ ${r.count}`}
          </div>
        ) : (
          // biome-ignore lint/suspicious/noArrayIndexKey: 同上
          <div key={i} data-op={r.op} style={COLORS[r.op]}>
            {`${SIGN[r.op]} ${r.text}`}
          </div>
        ),
      )}
    </pre>
  )
}
