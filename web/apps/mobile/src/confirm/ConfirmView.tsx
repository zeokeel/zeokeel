import {
  ApiError,
  type ConfirmationViewData,
  formatRemaining,
  getTimeZone,
  remainingSeconds,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { confirmIntro, type ParamLookups, type ParamRow, paramRows, plainParam as plain } from '@zeokeel/renderer'
import { errorText, RISK_TONE, StatusTag } from '@zeokeel/ui'
import { Button, Collapse, List, NoticeBar, Space } from 'antd-mobile'

export interface ConfirmViewProps {
  data: ConfirmationViewData
  now: Date
  onDecide: (decision: 'approve' | 'reject') => void
  onReauth: () => void
  deciding?: boolean
  /** 业务化的参数行（useMobileParamRows，ADR-263）；缺省时只按常见参数名显示。 */
  rows?: ParamRow[] | undefined
  /** 一句话说明（如技能步骤确认，ADR-373）：没有预览时作摘要；缺省时按默认查找算出。 */
  intro?: string | undefined
}

/** 确认页内容（/confirm/:id 与 428 弹层共用，第 12.4 节）。不渲染调用方提供的任何富文本。 */
export function ConfirmView({ data, now, onDecide, onReauth, deciding, rows, intro }: ConfirmViewProps) {
  const { t, i18n } = useTranslation()
  const left = remainingSeconds(data.expiresAt, now)
  const actionable = data.status === 'pending' && left > 0
  const shown = data.status === 'pending' && left === 0 ? 'expired' : data.status
  // 第一段摘要在前，技术详情（计划说明、内部参数）折叠（第 12.4 节，ADR-040）；旧数据没有拆分时整个预览作为摘要。
  const look: ParamLookups = {
    capabilityId: data.capabilityId,
    label: (k, p) => (i18n.exists(k) ? t(k, p ?? {}) : undefined),
  }
  const summary =
    data.summary ??
    (data.details === undefined && data.preview !== undefined && data.preview !== null
      ? plain(data.preview)
      : undefined) ??
    intro ??
    confirmIntro(data.params, look)
  const internal = data.internalParams ?? []
  const allRows =
    rows ??
    paramRows(
      data.params,
      [],
      {
        locale: i18n.language,
        timeZone: getTimeZone(),
        yes: t('common.yes'),
        no: t('common.no'),
      },
      look,
    )
  // 查不到名称的系统编号（N1，ADR-373）：放进技术详情
  const shownRows = allRows.filter((r) => !r.internal)
  const hidden = allRows.filter((r) => r.internal)
  return (
    <div className="m-confirm">
      <List>
        <List.Item extra={data.capabilityTitle}>{t('confirm.capability')}</List.Item>
        {data.appTitle && <List.Item extra={data.appTitle}>{t('confirm.app')}</List.Item>}
        <List.Item extra={data.clientName}>{t('confirm.client')}</List.Item>
        <List.Item
          extra={
            <StatusTag tone={RISK_TONE[data.risk] ?? 'warning'} data-risk={data.risk}>
              {t(`confirm.riskLevel.${data.risk}`)}
            </StatusTag>
          }
        >
          {t('confirm.risk')}
        </List.Item>
      </List>
      {summary !== undefined && (
        <List header={t('confirm.summary')}>
          <List.Item>
            <div className="m-pre" data-section="summary">
              {summary}
            </div>
          </List.Item>
        </List>
      )}
      {shownRows.length > 0 && (
        <List header={t('confirm.params')}>
          {shownRows.map((p) => (
            <List.Item key={p.name} description={p.text} data-param={p.name}>
              {p.title}
            </List.Item>
          ))}
        </List>
      )}
      {(data.details !== undefined || internal.length > 0 || hidden.length > 0) && (
        <Collapse>
          <Collapse.Panel key="details" title={t('confirm.details')}>
            {hidden.map((r) => (
              <div key={r.name} className="m-pre">
                {r.title}: {r.text}
              </div>
            ))}
            {internal.map((p) => (
              <div key={p.name} className="m-pre">
                {p.title}: {plain(p.value)}
              </div>
            ))}
            {data.details !== undefined && <div className="m-pre">{data.details}</div>}
          </Collapse.Panel>
        </Collapse>
      )}
      <div className="m-confirm-status" data-status={shown}>
        {t(`confirm.status.${shown}`)}
        {actionable ? ` · ${t('confirm.expiresIn', { time: formatRemaining(left) })}` : ''}
      </div>
      {data.error && <NoticeBar color="error" content={errorText(t, new ApiError(0, data.error))} wrap />}
      {actionable && data.reauthRequired && (
        <Space direction="vertical" block>
          <NoticeBar color="alert" content={t('confirm.reauthHint')} wrap />
          <Button block color="primary" data-action="reauth" onClick={onReauth}>
            {t('confirm.reauth')}
          </Button>
        </Space>
      )}
      {actionable && !data.reauthRequired && (
        <Space direction="vertical" block>
          <Button
            block
            color={data.risk === 'low' ? 'primary' : 'danger'}
            data-action="approve"
            loading={deciding}
            onClick={() => onDecide('approve')}
          >
            {t('confirm.approve')}
          </Button>
          <Button block data-action="reject" disabled={deciding} onClick={() => onDecide('reject')}>
            {t('confirm.reject')}
          </Button>
        </Space>
      )}
    </div>
  )
}
