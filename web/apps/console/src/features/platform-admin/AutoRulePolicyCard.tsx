import { useQuery, useQueryClient } from '@tanstack/react-query'
import { type AutoRuleMaxRisk, type AutoRulePolicy, getAutoRulePolicy, setAutoRulePolicy } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { tokens } from '@zeokeel/ui'
import { Card, Select, Space, Switch, Typography } from 'antd'
import { idem, useAction } from '../../shared/useAction.ts'

export const AUTO_RULE_POLICY_KEY = ['assistant.autoRulePolicy'] as const

/** 管理员卡片（纯视图）：开关、最高风险、全员规则数量（不含内容）。 */
export function AutoRulePolicyView({
  policy,
  busy,
  onChange,
}: {
  policy: AutoRulePolicy & { activeRules: number; users: number }
  busy?: boolean
  onChange: (p: Partial<AutoRulePolicy>) => void
}) {
  const { t } = useTranslation()
  return (
    <Card data-zk="auto-rule-policy" title={t('autoRule.admin.title')}>
      <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
        {policy.autoApprove !== undefined && (
          <div>
            <Space>
              <Switch
                checked={policy.autoApprove}
                loading={busy}
                data-action="auto-rule-policy-auto-approve"
                aria-label={t('autoRule.admin.autoApprove')}
                onChange={(v) => onChange({ autoApprove: v })}
              />
              <span>{t('autoRule.admin.autoApprove')}</span>
            </Space>
            <div style={{ fontSize: tokens.font.size.xs }}>
              <Typography.Text type="secondary">{t('autoRule.admin.autoApproveHint')}</Typography.Text>
            </div>
          </div>
        )}
        <Typography.Text type="secondary">{t('autoRule.admin.intro')}</Typography.Text>
        <Space wrap size="large">
          <Space>
            <Switch
              checked={policy.enabled}
              loading={busy}
              data-action="auto-rule-policy-enabled"
              aria-label={t('autoRule.admin.enabled')}
              onChange={(v) => onChange({ enabled: v })}
            />
            <span>{t('autoRule.admin.enabled')}</span>
          </Space>
          <Space>
            <span>{t('autoRule.admin.maxRisk')}</span>
            <Select<AutoRuleMaxRisk>
              value={policy.maxRisk}
              disabled={busy || !policy.enabled}
              data-zk="auto-rule-policy-max-risk"
              style={{ minWidth: 160 }}
              onChange={(v) => onChange({ maxRisk: v })}
              options={(['low', 'medium'] as const).map((r) => ({ value: r, label: t(`autoRule.admin.risk.${r}`) }))}
            />
          </Space>
        </Space>
        <div>
          <Typography.Text data-zk="auto-rule-policy-stats">
            {t('autoRule.admin.stats', { users: policy.users, rules: policy.activeRules })}
          </Typography.Text>
          <div style={{ fontSize: tokens.font.size.xs }}>
            <Typography.Text type="secondary">{t('autoRule.admin.statsHint')}</Typography.Text>
          </div>
        </div>
      </Space>
    </Card>
  )
}

/** "AI 助理就绪" 页上的 "助理自动执行规则" 卡片（仅平台管理员；无权限或读取失败时不显示）。 */
export function AutoRulePolicyCard() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const q = useQuery({
    queryKey: AUTO_RULE_POLICY_KEY,
    retry: false,
    queryFn: ({ signal }) => getAutoRulePolicy(client, { signal }),
  })
  if (!q.data) return null
  return (
    <AutoRulePolicyView
      policy={q.data}
      busy={busy}
      onChange={(p) =>
        void run(async () => {
          await setAutoRulePolicy(client, p, idem())
          void message.success(t('autoRule.admin.saved'))
          await qc.invalidateQueries({ queryKey: AUTO_RULE_POLICY_KEY })
        })
      }
    />
  )
}
