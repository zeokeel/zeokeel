import { type FieldMeta, formatValue, statusColors, useFormatOptions as useFormat } from '@zeokeel/renderer'
import { type StatusColor, StatusTag } from '@zeokeel/ui'
import { Card } from 'antd-mobile'
import type { ReactNode } from 'react'
import type { CardSpec } from './model.ts'

export interface RecordCardProps {
  spec: CardSpec
  title: string
  row: Record<string, unknown>
  onOpen: () => void
}

/** 字段值：声明了 x-zeokeel-ui.colors 的枚举（如服务时限状态）显示为颜色徽标，其余为文本。 */
function fieldValue(f: FieldMeta, v: unknown, text: string): ReactNode {
  const color = typeof v === 'string' ? statusColors(f)?.[v] : undefined
  if (!color || !text) return text || '—'
  return (
    <StatusTag color={color as StatusColor} data-status-color={color}>
      {text}
    </StatusTag>
  )
}

/** 卡片式列表的一条记录（第 12.6 节）：标题、状态、若干字段。 */
export function RecordCard({ spec, title, row, onOpen }: RecordCardProps) {
  const fmt = useFormat()
  const raw = spec.state ? row[spec.state.name] : undefined
  const state = spec.state ? formatValue(spec.state, raw, fmt) : ''
  const stateColors = spec.state ? statusColors(spec.state) : undefined
  return (
    <Card
      className="m-card"
      data-id={String(row.id ?? '')}
      onClick={onOpen}
      title={<span className="m-card-title">{title}</span>}
      extra={
        state ? (
          <StatusTag
            value={typeof raw === 'string' ? raw : ''}
            label={state}
            {...(stateColors ? { colors: stateColors } : {})}
            {...(spec.stateMachine ? { stateMachine: spec.stateMachine } : {})}
          />
        ) : undefined
      }
    >
      <dl className="m-card-fields">
        {spec.fields.map((f) => (
          <div key={f.name} className="m-card-field">
            <dt>{f.title}</dt>
            <dd>{fieldValue(f, row[f.name], formatValue(f, row[f.name], fmt))}</dd>
          </div>
        ))}
      </dl>
    </Card>
  )
}
