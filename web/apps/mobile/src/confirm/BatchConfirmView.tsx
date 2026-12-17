import {
  type BatchConfirmData,
  batchCounts,
  batchPhase,
  type ConfirmationViewData,
  diffSegments,
  formatRemaining,
  previewNames,
  remainingSeconds,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { Button, Checkbox, ProgressBar, Space, TextArea } from 'antd-mobile'
import { useState } from 'react'

const FOLD_CHARS = 80

export type BatchDecision = 'approve' | 'reject' | 'modify'

export interface BatchConfirmViewProps {
  data: ConfirmationViewData
  now: Date
  deciding?: boolean
  onDecide: (decision: BatchDecision, opts?: { rememberRule?: boolean; instruction?: string }) => void
  onRetry?: () => void
  retrying?: boolean
  modified?: boolean
}

/** 批量确认卡（手机端，第 23.5.7.4 节，ADR-388）：与桌面同样的内容，按钮纵向排列。 */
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
  const chars = Array.from(b.mainContent)
  const long = chars.length > FOLD_CHARS
  const differs = b.items.filter((it) => it.differs)
  const failed = b.items.filter((it) => it.status === 'failed')
  const left = remainingSeconds(data.expiresAt, now)

  return (
    <div className="m-confirm m-batch" data-zk="batch-confirm" data-phase={phase} data-status={data.status}>
      <div className="m-batch-title">{data.capabilityTitle}</div>
      <div className="m-batch-row" data-section="targets">
        <span className="m-batch-label">{t(isSend ? 'batchConfirm.toSend' : 'batchConfirm.to')}</span>
        <div>
          {nameText}
          {rest > 0 && (
            <button
              type="button"
              className="m-batch-link"
              data-action="batch-toggle-names"
              onClick={() => setShowNames((v) => !v)}
            >
              {t(showNames ? 'batchConfirm.collapseNames' : 'batchConfirm.expandNames')}
            </button>
          )}
          {showNames && (
            <ol className="m-batch-list">
              {b.items.map((it) => (
                <li key={it.index}>{it.target}</li>
              ))}
            </ol>
          )}
        </div>
      </div>
      {b.mainContent !== '' && (
        <div className="m-batch-row" data-section="content">
          <span className="m-batch-label">{t('batchConfirm.content')}</span>
          <div>
            <div className="m-pre">{long && !showFull ? `${chars.slice(0, FOLD_CHARS).join('')}…` : b.mainContent}</div>
            {long && (
              <button
                type="button"
                className="m-batch-link"
                data-action="batch-toggle-full"
                onClick={() => setShowFull((v) => !v)}
              >
                {t(showFull ? 'batchConfirm.collapseText' : 'batchConfirm.fullText')}
              </button>
            )}
            {differs.length > 0 && (
              <div>
                <span className="m-batch-weak">
                  {t(isSend ? 'batchConfirm.differSend' : 'batchConfirm.differ', { count: differs.length })}
                </span>
                <button
                  type="button"
                  className="m-batch-link"
                  data-action="batch-toggle-diff"
                  onClick={() => setShowDiff((v) => !v)}
                >
                  {t(showDiff ? 'batchConfirm.hideDiff' : 'batchConfirm.viewDiff')}
                </button>
                {showDiff && (
                  <div className="m-batch-diff">
                    {differs.map((it) => (
                      <div key={it.index}>
                        <strong>{it.target}</strong>
                        {it.diff ? <span className="m-batch-weak">{`（${it.diff}）`}</span> : null}
                        <div className="m-pre">
                          {diffSegments(b.mainContent, it.content).map((seg, i) =>
                            seg.changed ? (
                              // biome-ignore lint/suspicious/noArrayIndexKey: 片段顺序固定
                              <mark key={i}>{seg.text}</mark>
                            ) : (
                              // biome-ignore lint/suspicious/noArrayIndexKey: 片段顺序固定
                              <span key={i}>{seg.text}</span>
                            ),
                          )}
                        </div>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>
        </div>
      )}
      {b.identity && (
        <div className="m-batch-row" data-section="identity">
          <span className="m-batch-label">{t('batchConfirm.identity')}</span>
          <span>{b.identity}</span>
        </div>
      )}
      {phase === 'pending' && !editing && (
        <Space direction="vertical" block>
          {b.ruleAvailable && (
            <Checkbox checked={remember} onChange={setRemember} data-action="batch-remember">
              {t(isSend ? 'batchConfirm.rule' : 'batchConfirm.ruleGeneric')}
            </Checkbox>
          )}
          <Button
            block
            color="primary"
            data-action="batch-approve"
            loading={deciding}
            onClick={() => onDecide('approve', remember ? { rememberRule: true } : {})}
          >
            {t('batchConfirm.approveAll', { action })}
          </Button>
          <Button block data-action="batch-reject" disabled={deciding} onClick={() => onDecide('reject')}>
            {t('batchConfirm.reject', { action })}
          </Button>
          <Button block fill="none" data-action="batch-modify" disabled={deciding} onClick={() => setEditing(true)}>
            {t('batchConfirm.modify')}
          </Button>
          {left > 0 && (
            <span className="m-batch-weak">{t('batchConfirm.expiresIn', { time: formatRemaining(left), action })}</span>
          )}
        </Space>
      )}
      {phase === 'pending' && editing && (
        <Space direction="vertical" block>
          <span className="m-batch-weak">{t('batchConfirm.modifyHint')}</span>
          <TextArea
            autoFocus
            value={instruction}
            maxLength={2000}
            autoSize={{ minRows: 2, maxRows: 6 }}
            placeholder={t('batchConfirm.modifyPlaceholder')}
            onChange={setInstruction}
          />
          <Button
            block
            color="primary"
            data-action="batch-modify-submit"
            loading={deciding}
            disabled={instruction.trim() === ''}
            onClick={() => onDecide('modify', { instruction: instruction.trim() })}
          >
            {t('batchConfirm.modifySubmit')}
          </Button>
          <Button block data-action="batch-modify-cancel" disabled={deciding} onClick={() => setEditing(false)}>
            {t('batchConfirm.modifyCancel')}
          </Button>
        </Space>
      )}
      {phase === 'running' && (
        <div className="m-batch-row" data-zk="batch-progress">
          <div style={{ flex: 1 }}>
            {t('batchConfirm.progress', { action, done: counts.finished, total: counts.total })}
            <ProgressBar percent={counts.total ? Math.round((counts.finished / counts.total) * 100) : 0} />
          </div>
        </div>
      )}
      {phase === 'done' && (
        <div className="m-batch-result" data-zk="batch-result">
          <strong>
            {counts.failed === 0
              ? t('batchConfirm.allDone', { count: counts.succeeded, action })
              : counts.succeeded === 0
                ? t('batchConfirm.noneDone', { count: counts.failed })
                : t(isSend ? 'batchConfirm.partDoneSend' : 'batchConfirm.partDone', {
                    succeeded: counts.succeeded,
                    failed: counts.failed,
                    action,
                  })}
          </strong>
          {failed.length > 0 && (
            <>
              <ul className="m-batch-list">
                {failed.map((it) => (
                  <li key={it.index}>
                    {it.target}
                    <span className="m-batch-weak">{`：${it.error ?? t('batchConfirm.itemFailed')}`}</span>
                  </li>
                ))}
              </ul>
              {onRetry && (
                <Button block size="small" data-action="batch-retry" loading={retrying} onClick={onRetry}>
                  {t('batchConfirm.retry')}
                </Button>
              )}
            </>
          )}
        </div>
      )}
      {phase === 'rejected' && (
        <div className="m-confirm-status">
          {modified ? t('batchConfirm.modified') : t('batchConfirm.rejected', { action })}
        </div>
      )}
      {phase === 'expired' && <div className="m-confirm-status">{t('batchConfirm.expired', { action })}</div>}
      {data.decidedVia === 'wechat' && phase !== 'pending' && (
        <div className="m-confirm-status">{t('batchConfirm.viaWechat')}</div>
      )}
      {data.decidedVia === 'rule' && <div className="m-confirm-status">{t('batchConfirm.viaRule')}</div>}
      {b.note && <div className="m-confirm-status m-batch-note">{b.note}</div>}
    </div>
  )
}
