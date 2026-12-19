import type { FederationToolDef } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { tokens } from '@zeokeel/ui'
import { Card, Space, Tag, Typography } from 'antd'
import { defDiffRows, type SideRow, sideBySide } from './logic.ts'

const BG: Record<SideRow['kind'], { left?: string; right?: string }> = {
  same: {},
  changed: { left: 'rgba(255,77,79,0.12)', right: 'rgba(82,196,26,0.15)' },
  removed: { left: 'rgba(255,77,79,0.12)' },
  added: { right: 'rgba(82,196,26,0.15)' },
}

const cell = (text: string | undefined, bg: string | undefined) => (
  <td style={{ verticalAlign: 'top', width: '50%', background: bg, padding: '0 6px' }}>
    <pre style={{ margin: 0, whiteSpace: 'pre-wrap', wordBreak: 'break-word', fontSize: tokens.font.size.xs }}>
      {text ?? ''}
    </pre>
  </td>
)

/** 并排 diff：左为已批准的定义，右为外部当前的定义。全部按纯文本显示（外部文本不可信）。 */
export function DefDiff({ approved, current }: { approved: FederationToolDef | null; current: FederationToolDef }) {
  const { t } = useTranslation()
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      {defDiffRows(approved, current).map((r) => (
        <Card
          key={r.key}
          size="small"
          data-field={r.key}
          title={
            <Space>
              {t(`federation.field.${r.key}`)}
              {!r.changed && <Tag>{t('federation.unchanged')}</Tag>}
            </Space>
          }
        >
          <table style={{ width: '100%', borderCollapse: 'collapse', tableLayout: 'fixed' }}>
            <thead>
              <tr>
                <th style={{ textAlign: 'left' }}>
                  <Typography.Text type="secondary">
                    {t('federation.approved')}
                    {!approved && ` ${t('federation.noApproved')}`}
                  </Typography.Text>
                </th>
                <th style={{ textAlign: 'left' }}>
                  <Typography.Text type="secondary">{t('federation.current')}</Typography.Text>
                </th>
              </tr>
            </thead>
            <tbody>
              {sideBySide(r.old, r.new).map((row, i) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: 行顺序固定
                <tr key={i} data-kind={row.kind}>
                  {cell(row.left, BG[row.kind].left)}
                  {cell(row.right, BG[row.kind].right)}
                </tr>
              ))}
            </tbody>
          </table>
        </Card>
      ))}
    </Space>
  )
}
