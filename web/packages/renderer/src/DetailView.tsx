import { useTranslation } from '@zeokeel/i18n'
import type { ViewTypes } from '@zeokeel/schema-types'
import { cssVar, tokens } from '@zeokeel/ui'
import { Button, Card, Descriptions, Space } from 'antd'
import { type ReactNode, useState } from 'react'
import { formatValue } from './format.ts'
import { splitBlankFields } from './recordHeading.ts'
import { detailFields, type FieldMeta, type ObjectSchema } from './schema.ts'
import { useFormatOptions } from './useFormat.ts'

export type DetailSection = ViewTypes.DetailSection

const TITLE_KEY: Record<DetailSection['type'], string> = {
  fields: 'view.fields',
  related: 'view.related',
  history: 'view.history',
  files: 'view.files',
  approvals: 'view.approvals',
  comments: 'view.comments',
}

export interface DetailViewProps {
  schema: ObjectSchema
  record: Record<string, unknown>
  sections: readonly DetailSection[]
  /** 非字段区（关联、历史、附件、审批、评论）的内容，由容器取数后渲染。 */
  renderSection?: (s: DetailSection, index: number) => ReactNode
}

/** View(detail)：按 sections 渲染（第 5.11 节、第 12.3.2 节）。 */
export function DetailView({ schema, record, sections, renderSection }: DetailViewProps) {
  const { t } = useTranslation()
  const all = detailFields(schema)
  return (
    <Space orientation="vertical" style={{ width: '100%' }} size="middle">
      {sections.map((s, i) => {
        const title = s.title ?? t(TITLE_KEY[s.type])
        if (s.type === 'fields') {
          const fields = s.fields ? all.filter((f) => s.fields?.includes(f.name)) : all
          return (
            // biome-ignore lint/suspicious/noArrayIndexKey: 区块顺序固定
            <Card key={i} size="small" title={title}>
              <FieldList fields={fields} record={record} />
            </Card>
          )
        }
        const body = renderSection?.(s, i)
        if (body === undefined || body === null) return null
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: 区块顺序固定
          <Card key={i} size="small" title={title} data-section={s.type}>
            {body}
          </Card>
        )
      })}
    </Space>
  )
}

/**
 * 字段区（ADR-138）：无边框的两列描述列表，标签为次要色；空字段默认收起为 "另有 N 个空字段"，
 * 展开后空值以弱化的 "—" 显示。
 */
function FieldList({ fields, record }: { fields: readonly FieldMeta[]; record: Record<string, unknown> }) {
  const { t } = useTranslation()
  const fmt = useFormatOptions()
  const [showBlank, setShowBlank] = useState(false)
  const { filled, blank } = splitBlankFields(fields, record)
  const shown = showBlank ? fields : filled
  return (
    <div data-zk="detail-fields">
      {shown.length > 0 && (
        <Descriptions
          column={{ xs: 1, sm: 1, md: 2 }}
          colon={false}
          size="small"
          styles={{ label: { color: cssVar('color.textSecondary'), width: 120 } }}
          items={shown.map((f) => {
            const blankValue = blank.includes(f)
            return {
              key: f.name,
              label: f.title,
              children: blankValue ? (
                <span style={{ color: cssVar('color.textTertiary') }}>—</span>
              ) : (
                formatValue(f, record[f.name], fmt)
              ),
            }
          })}
        />
      )}
      {blank.length > 0 && (
        <Button
          type="link"
          size="small"
          data-action="toggle-empty-fields"
          aria-expanded={showBlank}
          onClick={() => setShowBlank((v) => !v)}
          style={{ paddingInline: 0, marginTop: shown.length > 0 ? tokens.space[1] : 0 }}
        >
          {showBlank ? t('runtime.detail.hideEmpty') : t('runtime.detail.emptyFields', { count: blank.length })}
        </Button>
      )}
    </div>
  )
}
