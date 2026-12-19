import { useQuery } from '@tanstack/react-query'
import {
  type AutoRuleOptions,
  type AutoRuleScope,
  createAutoRule,
  getAutoRuleOptions,
  revokeAutoRule,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, tokens } from '@zeokeel/ui'
import { App, Button, Popover, Radio, Select, Space, Typography } from 'antd'
import { useState } from 'react'
import { Link } from 'react-router'
import { idem } from '../../shared/useAction.ts'

/** 设置页地址（确认卡与对话提示里的 "去管理" 链接）。 */
export const AUTO_RULES_PATH = '/me/assistant-rules'

/** 确认卡可设范围的查询键。 */
export const autoRuleOptionsKey = (confirmationId: string) => ['assistant.autoRule.options', confirmationId] as const

const DEFAULT_DAYS = [30, 90, 180, 365]

/** "总是允许" 表单（纯视图）：范围单选（含覆盖的操作）、有效期、说明与按钮。 */
export function AlwaysAllowForm({
  options,
  scope,
  days,
  saving,
  onScope,
  onDays,
  onSave,
  onCancel,
}: {
  options: AutoRuleOptions
  scope: AutoRuleScope
  days: number
  saving?: boolean
  onScope: (s: AutoRuleScope) => void
  onDays: (d: number) => void
  onSave: () => void
  onCancel: () => void
}) {
  const { t } = useTranslation()
  const dayChoices = options.days?.length ? options.days : DEFAULT_DAYS
  return (
    <div
      data-zk="assistant-always-allow-form"
      style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3], maxWidth: 360 }}
    >
      <Typography.Text strong>{t('autoRule.formTitle')}</Typography.Text>
      <div>
        <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
          {t('autoRule.scopeLabel')}
        </Typography.Text>
        <Radio.Group
          value={scope}
          onChange={(e) => onScope(e.target.value as AutoRuleScope)}
          style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2], marginTop: tokens.space[1] }}
        >
          {options.scopes.map((o) => (
            <Radio key={o.scope} value={o.scope} data-scope={o.scope}>
              <span style={{ display: 'inline-flex', flexDirection: 'column' }}>
                <span>{`${t(`autoRule.scope.${o.scope}`)}：${o.label}`}</span>
                {o.scope === 'object' && o.covers.length > 0 && (
                  <span style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>
                    {t('autoRule.covers', { list: o.covers.join('、') })}
                  </span>
                )}
              </span>
            </Radio>
          ))}
        </Radio.Group>
      </div>
      <Space>
        <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
          {t('autoRule.daysLabel')}
        </Typography.Text>
        <Select
          size="small"
          value={days}
          onChange={(v) => onDays(v)}
          data-zk="assistant-always-allow-days"
          options={dayChoices.map((d) => ({ value: d, label: t('autoRule.days', { count: d }) }))}
          style={{ minWidth: 96 }}
        />
      </Space>
      <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
        {t('autoRule.note')}
      </Typography.Text>
      <Space>
        <Button type="primary" size="small" loading={saving} data-action="assistant-always-allow-save" onClick={onSave}>
          {t('autoRule.save')}
        </Button>
        <Button size="small" disabled={saving} onClick={onCancel}>
          {t('autoRule.cancel')}
        </Button>
      </Space>
    </div>
  )
}

/**
 * 确认卡上的 "总是允许…"（ADR-265）：只有符合条件（低 / 中风险、非删除、应用写操作、管理员未关闭）时出现；
 * 保存后先建规则，再允许执行本次操作。
 */
export function AlwaysAllowAction({
  confirmationId,
  deciding,
  approve,
}: {
  confirmationId: string
  deciding?: boolean
  approve: () => Promise<void>
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const [open, setOpen] = useState(false)
  const [scope, setScope] = useState<AutoRuleScope>()
  const [days, setDays] = useState<number>()
  const [saving, setSaving] = useState(false)
  const q = useQuery({
    queryKey: autoRuleOptionsKey(confirmationId),
    retry: false,
    staleTime: 60_000,
    queryFn: ({ signal }) => getAutoRuleOptions(client, confirmationId, { signal }),
  })
  const opts = q.data
  if (!opts?.eligible || opts.scopes.length === 0) return null
  const curScope = scope ?? (opts.scopes[0]?.scope as AutoRuleScope)
  const curDays = days ?? opts.defaultDays ?? 90
  const save = async () => {
    setSaving(true)
    try {
      const rule = await createAutoRule(client, { confirmationId, scope: curScope, days: curDays }, idem())
      void message.success(t(rule.extended ? 'autoRule.extended' : 'autoRule.saved'))
      setOpen(false)
      await approve()
    } catch (e) {
      void message.error(errorText(t, e))
    } finally {
      setSaving(false)
    }
  }
  return (
    <Popover
      open={open}
      onOpenChange={(v) => !saving && setOpen(v)}
      trigger="click"
      placement="bottomLeft"
      content={
        <AlwaysAllowForm
          options={opts}
          scope={curScope}
          days={curDays}
          saving={saving}
          onScope={setScope}
          onDays={setDays}
          onSave={() => void save()}
          onCancel={() => setOpen(false)}
        />
      }
    >
      <Button
        type="link"
        size="small"
        disabled={deciding}
        data-action="assistant-always-allow"
        title={t('autoRule.actionHint')}
      >
        {t('autoRule.action')}
      </Button>
    </Popover>
  )
}

/** 对话中的 "按你的规则自动执行：…（撤销规则）"（ADR-266）。纯视图：撤销状态由调用方给出。 */
export function AutoRuleNoticeView({
  title,
  label,
  revoked,
  busy,
  onRevoke,
}: {
  title?: string
  label: string
  revoked?: boolean
  busy?: boolean
  onRevoke: () => void
}) {
  const { t } = useTranslation()
  return (
    <span
      data-zk="chat-notice"
      data-code="auto_rule"
      style={{
        display: 'inline-flex',
        flexWrap: 'wrap',
        alignItems: 'center',
        gap: tokens.space[1],
        color: cssVar('color.textTertiary'),
        fontSize: tokens.font.size.xs,
      }}
    >
      <span title={t('autoRule.appliedRule', { label })}>{t('autoRule.applied', { title: title || label })}</span>
      {revoked ? (
        <span data-state="revoked">{`（${t('autoRule.revoked')}）`}</span>
      ) : (
        <>
          <Button
            type="link"
            size="small"
            loading={busy}
            data-action="assistant-auto-rule-revoke"
            onClick={onRevoke}
            style={{ padding: 0, height: 'auto', fontSize: tokens.font.size.xs }}
          >
            {t('autoRule.revoke')}
          </Button>
          <Link
            to={AUTO_RULES_PATH}
            style={{ fontSize: tokens.font.size.xs, color: cssVar('color.primary') }}
            data-action="assistant-auto-rules-open"
          >
            {t('autoRule.manage')}
          </Link>
        </>
      )}
    </span>
  )
}

/** 对话提示（带撤销）：撤销一次后同一规则的其他提示也显示已撤销。 */
export function AutoRuleNotice({ ruleId, label, title }: { ruleId: string; label: string; title?: string }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const [busy, setBusy] = useState(false)
  const [revoked, setRevoked] = useState(() => revokedRules.has(ruleId))
  const revoke = async () => {
    setBusy(true)
    try {
      await revokeAutoRule(client, ruleId, idem())
      revokedRules.add(ruleId)
      setRevoked(true)
      void message.success(t('autoRule.revoked'))
    } catch (e) {
      void message.error(errorText(t, e))
    } finally {
      setBusy(false)
    }
  }
  return <AutoRuleNoticeView label={label} title={title} revoked={revoked} busy={busy} onRevoke={() => void revoke()} />
}

/** 本页会话内已撤销的规则（同一规则的多条提示一致显示）。 */
const revokedRules = new Set<string>()
