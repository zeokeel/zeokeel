// /me/assistant-rules：助理自动执行规则的查看与撤销（第 21.8.5 节，ADR-264、ADR-290）。
// 规则只能在确认卡上 "总是允许…" 创建；这里列出本人的规则，撤销需二次确认，撤销后同类操作重新请你确认。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { type AutoRule, type AutoRulePolicy, listAutoRules, revokeAutoRule } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, StatusTag, useDateTimeFormat } from '@zeokeel/ui'
import { Button, Dialog, List, Toast } from 'antd-mobile'
import { idem } from '../client.ts'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'

export const AUTO_RULES_KEY = ['platform.assistant.auto_rule.list'] as const

export function MobileAutoRulesPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const f = useDateTimeFormat()
  const q = useQuery<{ items: AutoRule[]; policy: AutoRulePolicy }>({
    queryKey: AUTO_RULES_KEY,
    queryFn: ({ signal }) => listAutoRules(client, { signal }),
  })
  const revoke = async (r: AutoRule) => {
    if (!(await Dialog.confirm({ content: t('mobileMe.autoRuleRevokeConfirm', { label: r.label }) }))) return
    try {
      await revokeAutoRule(client, r.id, idem())
      Toast.show({ icon: 'success', content: t('mobileMe.autoRuleRevoked') })
      await qc.invalidateQueries({ queryKey: AUTO_RULES_KEY })
    } catch (e) {
      Toast.show({ content: errorText(t, e) })
    }
  }
  const items = q.data?.items ?? []
  return (
    <Page title={t('mobileMe.autoRules')}>
      <div data-zk="m-auto-rules">
        <div className="m-pad" style={{ color: 'var(--adm-color-weak)' }}>
          {q.data && !q.data.policy.enabled ? t('mobileMe.autoRulesDisabled') : t('mobileMe.autoRulesIntro')}
        </div>
        {q.error && <ErrorView error={q.error} onRetry={() => void q.refetch()} />}
        {q.isPending ? (
          <Loading />
        ) : (
          <List>
            {items.length === 0 && <List.Item>{t('mobileMe.autoRulesEmpty')}</List.Item>}
            {items.map((r) => (
              <List.Item
                key={r.id}
                data-zk="m-auto-rule"
                description={
                  <>
                    <div>{t('mobileMe.autoRuleCovers', { covers: r.covers.join('、') })}</div>
                    <div>
                      {r.expiresAt
                        ? t('mobileMe.autoRuleExpires', { date: f.date(r.expiresAt) })
                        : t('mobileMe.autoRuleNoExpiry')}
                      {' · '}
                      {t('mobileMe.autoRuleUsed', { count: r.useCount ?? 0 })}
                    </div>
                  </>
                }
                extra={
                  <Button
                    size="mini"
                    color="danger"
                    fill="outline"
                    data-action="m-auto-rule-revoke"
                    onClick={() => void revoke(r)}
                  >
                    {t('mobileMe.autoRuleRevoke')}
                  </Button>
                }
              >
                {r.label} {r.expired && <StatusTag tone="neutral">{t('mobileMe.autoRuleExpired')}</StatusTag>}
              </List.Item>
            ))}
          </List>
        )}
      </div>
    </Page>
  )
}
