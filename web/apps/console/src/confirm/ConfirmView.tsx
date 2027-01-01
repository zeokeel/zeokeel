import { ApiError, type ConfirmationViewData, formatRemaining, remainingSeconds } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { errorText, RISK_TONE, SectionTitle, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Collapse, Descriptions, Space, Table, Typography } from 'antd'
import type { ReactNode } from 'react'
import { type ParamRow, plain, paramRows as plainRows } from './params.ts'

export type { ConfirmationViewData } from '@zeokeel/api-client'

export interface ConfirmViewProps {
  data: ConfirmationViewData
  now: Date
  onDecide: (decision: 'approve' | 'reject') => void
  onReauth: () => void
  deciding?: boolean
  /** 参数的显示行（业务名称 + 格式化后的值，ADR-217，由 useConfirmParamRows 得到）；缺省时按输入 Schema 标题与纯文本。 */
  paramRows?: ParamRow[]
  /**
   * 版式：page（确认页与 428 对话框，默认）；inline（助理对话内嵌，ADR-243）——一行 "应用 · 操作" + 风险标签，
   * 不显示客户端表格。
   */
  variant?: 'page' | 'inline'
  /** 按钮文案（对话内用 "允许执行 / 不执行"）；缺省用确认页文案。 */
  labels?: { approve: string; reject: string }
  /** 按钮行末尾的附加操作（助理对话里的 "总是允许…"，ADR-265）；只在可操作时显示。 */
  extra?: ReactNode
  /** 一句话说明（如技能步骤确认，confirmIntro，ADR-373）：确认页没有预览时作摘要；对话内嵌版式由卡片提示行显示。 */
  intro?: string | undefined
}

/** 确认页内容（/confirm/:id 与 428 对话框共用）。 */
export function ConfirmView({
  data,
  now,
  onDecide,
  onReauth,
  deciding,
  paramRows,
  variant,
  labels,
  extra,
  intro,
}: ConfirmViewProps) {
  const { t, i18n } = useTranslation()
  const left = remainingSeconds(data.expiresAt, now)
  const actionable = data.status === 'pending' && left > 0
  const shownStatus = data.status === 'pending' && left === 0 ? 'expired' : data.status
  // 第一段摘要在前，技术详情（计划说明、内部参数）折叠（第 12.4 节，ADR-040）；旧数据没有拆分时整个预览作为摘要。
  const inline = variant === 'inline'
  const summary =
    data.summary ??
    (data.details === undefined && data.preview !== undefined && data.preview !== null
      ? plain(data.preview)
      : undefined) ??
    (inline ? undefined : intro)
  const internal = data.internalParams ?? []
  const allRows =
    paramRows ??
    plainRows(
      data.params,
      [],
      { locale: 'zh-CN', timeZone: 'UTC', yes: t('common.yes'), no: t('common.no') },
      { capabilityId: data.capabilityId, label: (k, p) => (i18n.exists(k) ? t(k, p ?? {}) : undefined) },
    )
  // 查不到名称的系统编号（N1，ADR-373）：不在参数表里显示，放进技术详情
  const rows = allRows.filter((r) => !r.internal)
  const hidden = allRows.filter((r) => r.internal)

  const riskTag = (
    <StatusTag tone={RISK_TONE[data.risk] ?? 'warning'} data-risk={data.risk}>
      {inline
        ? t('confirm.riskWithLevel', { level: t(`confirm.riskLevel.${data.risk}`) })
        : t(`confirm.riskLevel.${data.risk}`)}
    </StatusTag>
  )
  return (
    <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
      {inline ? (
        <div
          data-zk="confirm-inline-head"
          style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: tokens.space[2] }}
        >
          <Typography.Text strong>
            {data.appTitle ? `${data.appTitle} · ${data.capabilityTitle}` : data.capabilityTitle}
          </Typography.Text>
          {riskTag}
          <Typography.Text type="secondary">{`${t('confirm.client')}：${data.clientName}`}</Typography.Text>
        </div>
      ) : (
        <Descriptions
          column={1}
          bordered
          size="small"
          items={[
            { key: 'cap', label: t('confirm.capability'), children: data.capabilityTitle },
            ...(data.appTitle ? [{ key: 'app', label: t('confirm.app'), children: data.appTitle }] : []),
            { key: 'client', label: t('confirm.client'), children: data.clientName },
            { key: 'risk', label: t('confirm.risk'), children: riskTag },
          ]}
        />
      )}
      {summary !== undefined && (
        <div data-section="summary">
          <SectionTitle>{t('confirm.summary')}</SectionTitle>
          <Typography.Paragraph strong style={{ marginBottom: 0 }}>
            {summary}
          </Typography.Paragraph>
        </div>
      )}
      {rows.length > 0 && (
        <div data-section="params">
          <SectionTitle>{t('confirm.params')}</SectionTitle>
          <Table
            size="small"
            pagination={false}
            rowKey="name"
            dataSource={rows}
            // 固定列宽 + 长值任意处折行：长 JSON / URL 不挤压参数名，也不撑出弹窗（ADR-550）
            tableLayout="fixed"
            columns={[
              { key: 'title', dataIndex: 'title', width: '30%' },
              {
                key: 'value',
                dataIndex: 'text',
                render: (v: string) => (
                  <span data-zk="confirm-param-value" style={{ overflowWrap: 'anywhere' }}>
                    {v}
                  </span>
                ),
              },
            ]}
            showHeader={false}
          />
        </div>
      )}
      {(data.details !== undefined || internal.length > 0 || hidden.length > 0) && (
        <Collapse
          size="small"
          ghost
          data-section="details"
          items={[
            {
              key: 'details',
              label: t('confirm.details'),
              children: (
                <Space orientation="vertical" style={{ width: '100%' }}>
                  {internal.length + hidden.length > 0 && (
                    <Descriptions
                      column={1}
                      size="small"
                      items={[
                        ...hidden.map((r) => ({ key: r.name, label: r.title, children: r.text })),
                        ...internal.map((p) => ({ key: p.name, label: p.title, children: plain(p.value) })),
                      ]}
                    />
                  )}
                  {data.details !== undefined && (
                    <pre
                      style={{
                        margin: 0,
                        maxHeight: 320,
                        overflow: 'auto',
                        fontSize: tokens.font.size.xs,
                        whiteSpace: 'pre-wrap',
                      }}
                    >
                      {data.details}
                    </pre>
                  )}
                </Space>
              ),
            },
          ]}
        />
      )}
      <div data-status={shownStatus}>
        <Typography.Text type="secondary">
          {t(`confirm.status.${shownStatus}`)}
          {actionable ? ` · ${t('confirm.expiresIn', { time: formatRemaining(left) })}` : ''}
        </Typography.Text>
      </div>
      {data.error && <Alert type="error" showIcon title={errorText(t, new ApiError(0, data.error))} />}
      {actionable && data.reauthRequired && (
        <Space orientation="vertical">
          <Alert type="warning" showIcon title={t('confirm.reauthHint')} />
          <Button type="primary" data-action="reauth" onClick={onReauth}>
            {t('confirm.reauth')}
          </Button>
        </Space>
      )}
      {actionable && !data.reauthRequired && (
        <Space>
          <Button
            type="primary"
            danger={data.risk !== 'low'}
            data-action="approve"
            loading={deciding}
            onClick={() => onDecide('approve')}
          >
            {labels?.approve ?? t('confirm.approve')}
          </Button>
          <Button data-action="reject" disabled={deciding} onClick={() => onDecide('reject')}>
            {labels?.reject ?? t('confirm.reject')}
          </Button>
          {extra}
        </Space>
      )}
    </Space>
  )
}
