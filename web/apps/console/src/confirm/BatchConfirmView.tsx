import {
  type BatchConfirmData,
  type BatchConfirmItem,
  batchCounts,
  batchPhase,
  type ConfirmationViewData,
  diffSegments,
  formatRemaining,
  previewNames,
  remainingSeconds,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, tokens } from '@zeokeel/ui'
import { Button, Checkbox, Input, Progress, Space, Typography } from 'antd'
import { useEffect, useRef, useState } from 'react'

/** 正文超过这个长度时折叠，点 "全文" 展开。 */
const FOLD_CHARS = 80

export type BatchDecision = 'approve' | 'reject' | 'modify'

export interface BatchConfirmViewProps {
  data: ConfirmationViewData
  now: Date
  deciding?: boolean
  onDecide: (decision: BatchDecision, opts?: { rememberRule?: boolean; instruction?: string }) => void
  onRetry?: () => void
  retrying?: boolean
  /** 本页刚提交了 "修改"：已取消的卡显示 "已让助理修改"。 */
  modified?: boolean
}

const rowStyle = { display: 'flex', gap: tokens.space[3], alignItems: 'flex-start', flexWrap: 'wrap' as const }
const growStyle = { flex: 1, minWidth: 0, flexBasis: tokens.space[5] * 8 }
const labelStyle = { minWidth: 40, flex: 'none' as const, color: cssVar('color.textSecondary') }

/** 一项与正文不同的地方高亮（只标出中间不同的一段）。 */
function DiffLine({ base, item }: { base: string; item: BatchConfirmItem }) {
  return (
    <div data-zk="batch-diff-item" style={{ padding: `${tokens.space[1]}px 0` }}>
      <Typography.Text strong>{item.target}</Typography.Text>
      {item.diff ? <Typography.Text type="secondary">{`（${item.diff}）`}</Typography.Text> : null}
      <div style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>
        {diffSegments(base, item.content).map((seg, i) =>
          seg.changed ? (
            <mark
              // biome-ignore lint/suspicious/noArrayIndexKey: 片段顺序固定
              key={i}
              data-changed="true"
              style={{
                background: cssVar('status.orange.bg'),
                color: 'inherit',
                paddingInline: tokens.space[1] / 2,
                borderRadius: tokens.radius.tag,
              }}
            >
              {seg.text}
            </mark>
          ) : (
            // biome-ignore lint/suspicious/noArrayIndexKey: 片段顺序固定
            <span key={i}>{seg.text}</span>
          ),
        )}
      </div>
    </div>
  )
}

/**
 * 批量确认卡（第 23.5.7.4 节，ADR-388）：一批只确认一次。对话卡片、确认页共用；
 * 名单 / 全文 / 差异可展开，执行中显示进度，结束后逐条列出失败项并可 "重试失败的"。
 */
export function BatchConfirmView({
  data,
  now,
  deciding,
  onDecide,
  onRetry,
  retrying,
  modified,
}: BatchConfirmViewProps) {
  const { t } = useTranslation()
  const b = data.batch as BatchConfirmData
  const [showNames, setShowNames] = useState(false)
  const [showFull, setShowFull] = useState(false)
  const [showDiff, setShowDiff] = useState(false)
  const [remember, setRemember] = useState(false)
  const [editing, setEditing] = useState(false)
  const [instruction, setInstruction] = useState('')
  const editRef = useRef<HTMLTextAreaElement | null>(null)
  useEffect(() => {
    if (editing) editRef.current?.focus()
  }, [editing])

  const action = b.action
  const isSend = action === '发送'
  const phase = batchPhase(data.status, data.expiresAt, now)
  const counts = batchCounts(b)
  const targets = b.items.map((it) => it.target)
  const { shown, rest } = previewNames(targets, 3)
  const nameText =
    rest > 0
      ? t(isSend ? 'batchConfirm.names' : 'batchConfirm.namesItems', { names: shown.join('、'), count: targets.length })
      : shown.join('、')
  const long = Array.from(b.mainContent).length > FOLD_CHARS
  const contentText = long && !showFull ? `${Array.from(b.mainContent).slice(0, FOLD_CHARS).join('')}…` : b.mainContent
  const differs = b.items.filter((it) => it.differs)
  const failed = b.items.filter((it) => it.status === 'failed')
  const left = remainingSeconds(data.expiresAt, now)

  return (
    <Space
      orientation="vertical"
      size="small"
      style={{ width: '100%' }}
      data-zk="batch-confirm"
      data-phase={phase}
      data-status={data.status}
    >
      <Typography.Text strong style={{ fontSize: tokens.font.size.md }} data-zk="batch-title">
        {data.capabilityTitle}
      </Typography.Text>

      <div style={rowStyle} data-section="targets">
        <span style={labelStyle}>{t(isSend ? 'batchConfirm.toSend' : 'batchConfirm.to')}</span>
        <div style={growStyle}>
          <span data-zk="batch-names">{nameText}</span>
          {rest > 0 && (
            <Button
              type="link"
              size="small"
              data-action="batch-toggle-names"
              aria-expanded={showNames}
              onClick={() => setShowNames((v) => !v)}
            >
              {t(showNames ? 'batchConfirm.collapseNames' : 'batchConfirm.expandNames')}
            </Button>
          )}
          {showNames && (
            <ol
              data-zk="batch-name-list"
              style={{
                margin: `${tokens.space[1]}px 0 0`,
                paddingLeft: tokens.space[5],
                maxHeight: 200,
                overflowY: 'auto',
              }}
            >
              {b.items.map((it) => (
                <li key={it.index}>{it.target}</li>
              ))}
            </ol>
          )}
        </div>
      </div>

      {b.mainContent !== '' && (
        <div style={rowStyle} data-section="content">
          <span style={labelStyle}>{t('batchConfirm.content')}</span>
          <div style={growStyle}>
            <div data-zk="batch-content" style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>
              {contentText}
            </div>
            {long && (
              <Button
                type="link"
                size="small"
                style={{ paddingInline: 0 }}
                data-action="batch-toggle-full"
                aria-expanded={showFull}
                onClick={() => setShowFull((v) => !v)}
              >
                {t(showFull ? 'batchConfirm.collapseText' : 'batchConfirm.fullText')}
              </Button>
            )}
            {differs.length > 0 && (
              <div>
                <Typography.Text type="secondary">
                  {t(isSend ? 'batchConfirm.differSend' : 'batchConfirm.differ', { count: differs.length })}
                </Typography.Text>
                <Button
                  type="link"
                  size="small"
                  data-action="batch-toggle-diff"
                  aria-expanded={showDiff}
                  onClick={() => setShowDiff((v) => !v)}
                >
                  {t(showDiff ? 'batchConfirm.hideDiff' : 'batchConfirm.viewDiff')}
                </Button>
                {showDiff && (
                  <div
                    data-zk="batch-diff"
                    style={{
                      borderLeftWidth: tokens.space[1] - 1,
                      borderLeftStyle: 'solid',
                      borderLeftColor: cssVar('color.border'),
                      paddingLeft: tokens.space[3],
                      maxHeight: 240,
                      overflowY: 'auto',
                    }}
                  >
                    {differs.map((it) => (
                      <DiffLine key={it.index} base={b.mainContent} item={it} />
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>
        </div>
      )}

      {b.identity && (
        <div style={rowStyle} data-section="identity">
          <span style={labelStyle}>{t('batchConfirm.identity')}</span>
          <span>{b.identity}</span>
        </div>
      )}

      {phase === 'pending' && !editing && (
        <>
          {b.ruleAvailable && (
            <Checkbox checked={remember} onChange={(e) => setRemember(e.target.checked)} data-action="batch-remember">
              {t(isSend ? 'batchConfirm.rule' : 'batchConfirm.ruleGeneric')}
            </Checkbox>
          )}
          <div className="zk-batch-actions" style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[2] }}>
            <Button
              type="primary"
              data-action="batch-approve"
              loading={deciding}
              onClick={() => onDecide('approve', remember ? { rememberRule: true } : {})}
            >
              {t('batchConfirm.approveAll', { action })}
            </Button>
            <Button data-action="batch-reject" disabled={deciding} onClick={() => onDecide('reject')}>
              {t('batchConfirm.reject', { action })}
            </Button>
            <Button
              autoInsertSpace={false}
              data-action="batch-modify"
              disabled={deciding}
              onClick={() => setEditing(true)}
            >
              {t('batchConfirm.modify')}
            </Button>
          </div>
          {left > 0 && (
            <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
              {t('batchConfirm.expiresIn', { time: formatRemaining(left), action })}
            </Typography.Text>
          )}
        </>
      )}

      {phase === 'pending' && editing && (
        <div data-zk="batch-modify" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
          <Typography.Text type="secondary">{t('batchConfirm.modifyHint')}</Typography.Text>
          <Input.TextArea
            ref={(el) => {
              editRef.current = el?.resizableTextArea?.textArea ?? null
            }}
            value={instruction}
            maxLength={2000}
            autoSize={{ minRows: 2, maxRows: 6 }}
            placeholder={t('batchConfirm.modifyPlaceholder')}
            onChange={(e) => setInstruction(e.target.value)}
            data-zk="batch-modify-input"
          />
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[2] }}>
            <Button
              type="primary"
              data-action="batch-modify-submit"
              loading={deciding}
              disabled={instruction.trim() === ''}
              onClick={() => onDecide('modify', { instruction: instruction.trim() })}
            >
              {t('batchConfirm.modifySubmit')}
            </Button>
            <Button
              autoInsertSpace={false}
              data-action="batch-modify-cancel"
              disabled={deciding}
              onClick={() => setEditing(false)}
            >
              {t('batchConfirm.modifyCancel')}
            </Button>
          </div>
        </div>
      )}

      {phase === 'running' && (
        <div data-zk="batch-progress">
          <Typography.Text>
            {t('batchConfirm.progress', { action, done: counts.finished, total: counts.total })}
          </Typography.Text>
          <Progress
            percent={counts.total ? Math.round((counts.finished / counts.total) * 100) : 0}
            showInfo={false}
            size="small"
            status="active"
          />
        </div>
      )}

      {phase === 'done' && (
        <div data-zk="batch-result" data-failed={counts.failed}>
          <Typography.Text strong style={{ color: counts.failed === 0 ? cssVar('color.success') : undefined }}>
            {counts.failed === 0
              ? t('batchConfirm.allDone', { count: counts.succeeded, action })
              : counts.succeeded === 0
                ? t('batchConfirm.noneDone', { count: counts.failed })
                : t(isSend ? 'batchConfirm.partDoneSend' : 'batchConfirm.partDone', {
                    succeeded: counts.succeeded,
                    failed: counts.failed,
                    action,
                  })}
          </Typography.Text>
          {failed.length > 0 && (
            <>
              <ul
                data-zk="batch-failed-list"
                style={{ margin: `${tokens.space[1]}px 0`, paddingLeft: tokens.space[5] }}
              >
                {failed.map((it) => (
                  <li key={it.index}>
                    <Typography.Text>{it.target}</Typography.Text>
                    <Typography.Text type="secondary">{`：${it.error ?? t('batchConfirm.itemFailed')}`}</Typography.Text>
                  </li>
                ))}
              </ul>
              {onRetry && (
                <Button size="small" data-action="batch-retry" loading={retrying} onClick={onRetry}>
                  {retrying ? t('batchConfirm.retrying') : t('batchConfirm.retry')}
                </Button>
              )}
            </>
          )}
        </div>
      )}

      {phase === 'rejected' && (
        <Typography.Text type="secondary" data-zk="batch-rejected">
          {modified ? t('batchConfirm.modified') : t('batchConfirm.rejected', { action })}
        </Typography.Text>
      )}
      {phase === 'expired' && (
        <Typography.Text type="secondary" data-zk="batch-expired">
          {t('batchConfirm.expired', { action })}
        </Typography.Text>
      )}
      {data.decidedVia === 'wechat' && phase !== 'pending' && (
        <Typography.Text type="secondary" data-zk="batch-via-wechat">
          {t('batchConfirm.viaWechat')}
        </Typography.Text>
      )}
      {data.decidedVia === 'rule' && (
        <Typography.Text type="secondary" data-zk="batch-via-rule">
          {t('batchConfirm.viaRule')}
        </Typography.Text>
      )}
      {b.note && (
        <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }} data-zk="batch-note">
          {b.note}
        </Typography.Text>
      )}
    </Space>
  )
}
