// "AI 模型" 页的测试连接结果（默认模型表单与 "更多模型" 卡片共用，第 14.2.1 节）。

import { CheckCircleFilled, CloseCircleFilled } from '@ant-design/icons'
import type { AssistantTestOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, tokens } from '@zeokeel/ui'

/** 低于该值时提示流式总超时偏短（生成完整应用的一次模型调用通常需要数分钟，ADR-030）。 */
const STREAM_LIMIT_LOW_MS = 5 * 60_000

export function TestResult({ r }: { r: AssistantTestOutput }) {
  const { t } = useTranslation()
  const ok = r.ok
  const limitMs = r.streamTimeoutMs ?? 0
  const limit =
    limitMs >= 60_000 && limitMs % 60_000 === 0
      ? t('aiModel.durMin', { n: limitMs / 60_000 })
      : t('aiModel.durSec', { n: Math.round(limitMs / 1000) })
  return (
    <div
      role="status"
      data-zk="ai-test-result"
      data-ok={ok}
      style={{ display: 'flex', alignItems: 'flex-start', gap: tokens.space[2], minWidth: 0 }}
    >
      {ok ? (
        <CheckCircleFilled
          aria-hidden="true"
          style={{ color: cssVar('color.success'), marginTop: tokens.space[1] - 1 }}
        />
      ) : (
        <CloseCircleFilled
          aria-hidden="true"
          style={{ color: cssVar('color.error'), marginTop: tokens.space[1] - 1 }}
        />
      )}
      <div style={{ minWidth: 0 }}>
        <div style={{ fontWeight: tokens.font.weight.medium, color: cssVar('color.text') }}>
          {ok ? t('aiModel.testOk', { ms: r.latencyMs ?? 0 }) : t('aiModel.testFail')}
        </div>
        <div style={{ color: cssVar('color.textSecondary'), overflowWrap: 'anywhere' }}>
          {ok ? t('aiModel.testOkReply', { model: r.model ?? '', reply: r.reply ?? '' }) : r.error?.message}
        </div>
        {limitMs > 0 && (
          <div data-zk="ai-stream-limit" style={{ color: cssVar('color.textSecondary') }}>
            {t('aiModel.streamLimit', { limit })}
            {limitMs < STREAM_LIMIT_LOW_MS && (
              <div style={{ color: cssVar('color.warning') }}>{t('aiModel.streamLimitLow')}</div>
            )}
          </div>
        )}
      </div>
    </div>
  )
}
