import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, hasAbility } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, usePermissions } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, px, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Button, Card, Input, Popconfirm, Skeleton, Space, Tag, Typography } from 'antd'
import { useMemo, useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import { AdminPage } from './AdminPage.tsx'
import { BrowserAdminOverview } from './BrowserAdminOverview.tsx'
import {
  type BrowserPolicy,
  type BrowserPolicySetInput,
  blocklistSaveInput,
  browserPolicyQuery,
  formatBlocklistText,
  isSavedPushFailure,
  POLICY_QUERY_KEY,
  parseBlocklistText,
  restoreDefaultInput,
  restorePolicy,
  saveBrowserPolicy,
} from './browserPolicy.ts'
import { NoPermission } from './NoPermission.tsx'

/**
 * /admin/browser：浏览器插件站点黑名单（platform.browser.policy.get / set，第 20.6.5 节）。
 * 只做三件事：编辑站点黑名单（默认值先行、行内校验）、恢复默认、只读展示硬禁止项；保存/恢复走确认流程。
 * 保存后推送到已连接会话；若已落库但推送失败，明确提示「已保存但推送失败」并读回实际名单。
 */
export function BrowserPolicyPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [draft, setDraft] = useState<string | null>(null)
  const me = usePermissions()
  // 直访兜底（第 20.6.5 节）：权限集含 admin.browser 才可读写站点黑名单；否则不启用任何查询、不渲染编辑内容
  const platformAdmin = hasAbility(me.data, 'admin.browser')
  const q = useQuery({ ...browserPolicyQuery(client), retry: false, enabled: platformAdmin })
  const policy = q.data

  // 已保存的名单是草稿的默认值：未编辑时直接派生，保存/恢复后清空草稿回到已保存状态
  const savedText = policy ? formatBlocklistText(policy.siteBlocklist) : ''
  const text = draft ?? savedText
  const parsed = useMemo(() => parseBlocklistText(text), [text])
  const dirty = draft !== null && draft !== savedText
  const invalid = parsed.problems.length > 0 || parsed.tooMany

  const applyPolicy = (next: BrowserPolicy) => {
    qc.setQueryData(POLICY_QUERY_KEY, next)
    setDraft(null)
  }

  const persist = (payload: BrowserPolicySetInput, successText: string) => {
    void run(async () => {
      try {
        const out = payload.restoreDefault
          ? await restorePolicy(client, idem())
          : await saveBrowserPolicy(client, payload, idem())
        applyPolicy(out)
        void message.success(successText)
      } catch (e) {
        // 已保存但推送到浏览器会话失败：后端返回 unavailable（可带 details.saved=true），
        // 读回实际名单核对；是「已保存」时给出明确文案，不显示成平台内部错误。
        if (e instanceof ApiError && e.code === 'unavailable') {
          const now = await client.call<BrowserPolicy>('platform.browser.policy.get', {}).catch(() => undefined)
          if (now) qc.setQueryData(POLICY_QUERY_KEY, now)
          if (isSavedPushFailure(e, payload, now)) {
            setDraft(null)
            throw new Error(t('browserPolicy.savedPushFailed'))
          }
        }
        throw e
      }
    })
  }

  const save = () => {
    if (invalid) return
    persist(blocklistSaveInput(parsed.entries), t('browserPolicy.saved'))
  }
  const restore = () => persist(restoreDefaultInput(), t('browserPolicy.restored'))

  const header = { title: t('browserPolicy.title'), description: t('browserPolicy.subtitle') }

  // 身份未确认 → 加载；身份读取失败 → 错误重试；非 platform_admin → 无权限态（不请求/不渲染策略编辑与保存/恢复）。
  if (me.isPending) {
    return (
      <div data-zk="browser-policy-page" data-state="loading">
        <AdminPage {...header}>
          <Card>
            <Skeleton active paragraph={{ rows: 6 }} />
          </Card>
        </AdminPage>
      </div>
    )
  }
  if (me.isError) {
    return (
      <div data-zk="browser-policy-page" data-state="error">
        <AdminPage {...header}>
          <Card>
            <ErrorState error={me.error} onRetry={() => void me.refetch()} />
          </Card>
        </AdminPage>
      </div>
    )
  }
  if (!platformAdmin) {
    return (
      <div data-zk="browser-policy-page" data-state="forbidden">
        <NoPermission pageKey="browser" zk="browser-no-access" />
      </div>
    )
  }

  return (
    <AdminPage {...header}>
      <BrowserAdminOverview />
      {q.isError && policy === undefined ? (
        <Card>
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        </Card>
      ) : policy === undefined ? (
        <Card>
          <Skeleton active paragraph={{ rows: 6 }} />
        </Card>
      ) : (
        <>
          <Alert
            type="info"
            showIcon
            data-zk="browser-policy-safety"
            style={{ marginBottom: tokens.space[4] }}
            title={t('browserPolicy.safetyTitle')}
            description={t('browserPolicy.safetyDesc')}
          />
          <Space orientation="vertical" size={tokens.layout.cardGap} style={{ width: '100%' }}>
            <Card data-zk="browser-policy-editor" title={t('browserPolicy.editorTitle')}>
              <Space orientation="vertical" size={tokens.space[3]} style={{ width: '100%' }}>
                <Space wrap size={tokens.space[2]}>
                  <StatusTag
                    tone={policy.isDefault ? 'neutral' : 'processing'}
                    data-zk="policy-kind"
                    data-default={policy.isDefault ? 'true' : 'false'}
                  >
                    {policy.isDefault ? t('browserPolicy.isDefault') : t('browserPolicy.isCustom')}
                  </StatusTag>
                  <Typography.Text type="secondary" data-zk="policy-count">
                    {t('browserPolicy.count', { count: parsed.entries.length })}
                  </Typography.Text>
                  {dirty && (
                    <StatusTag tone="warning" data-zk="policy-dirty">
                      {t('browserPolicy.dirty')}
                    </StatusTag>
                  )}
                </Space>
                <Input.TextArea
                  data-zk="blocklist-input"
                  aria-label={t('browserPolicy.editorTitle')}
                  value={text}
                  onChange={(e) => setDraft(e.target.value)}
                  placeholder={t('browserPolicy.placeholder')}
                  autoSize={{ minRows: 10, maxRows: 20 }}
                  style={{ fontFamily: tokens.font.familyMono, fontSize: tokens.font.size.base }}
                  disabled={busy}
                />
                <Typography.Text
                  type="secondary"
                  style={{ fontSize: tokens.font.size.xs, lineHeight: px(tokens.font.lineHeight.xs) }}
                >
                  {t('browserPolicy.editorHint')}
                </Typography.Text>
                {parsed.entries.length === 0 && parsed.problems.length === 0 && (
                  <div data-zk="policy-empty">
                    <EmptyState
                      size="inline"
                      illustration="list"
                      title={t('browserPolicy.empty')}
                      description={t('browserPolicy.emptyHint')}
                    />
                  </div>
                )}
                {parsed.problems.length > 0 && (
                  <Alert
                    type="error"
                    showIcon
                    data-zk="policy-errors"
                    title={t('browserPolicy.invalidTitle')}
                    description={
                      <div>
                        <ul style={{ margin: 0, paddingInlineStart: tokens.space[5] }}>
                          {parsed.problems.map((p) => (
                            <li key={`${p.line}-${p.raw}`}>
                              {t('browserPolicy.invalidLine', { line: p.line, raw: p.raw })}
                            </li>
                          ))}
                        </ul>
                        <div style={{ marginTop: tokens.space[1], color: cssVar('color.textSecondary') }}>
                          {t('browserPolicy.invalidHint')}
                        </div>
                      </div>
                    }
                  />
                )}
                {parsed.tooMany && (
                  <Alert
                    type="error"
                    showIcon
                    data-zk="policy-too-many"
                    title={t('browserPolicy.tooMany', { count: parsed.entries.length })}
                  />
                )}
                <Space wrap>
                  <Button
                    type="primary"
                    data-action="save-blocklist"
                    loading={busy}
                    disabled={busy || !dirty || invalid}
                    onClick={save}
                  >
                    {t('browserPolicy.save')}
                  </Button>
                  <Popconfirm
                    title={t('browserPolicy.restoreConfirm')}
                    okText={t('browserPolicy.restoreConfirmOk')}
                    cancelText={t('common.cancel')}
                    okButtonProps={{ danger: true }}
                    onConfirm={restore}
                    disabled={busy}
                  >
                    <Button data-action="restore-default" disabled={busy}>
                      {t('browserPolicy.restore')}
                    </Button>
                  </Popconfirm>
                </Space>
              </Space>
            </Card>
            <Card data-zk="browser-hard-forbidden" title={t('browserPolicy.hardTitle')}>
              <Typography.Paragraph type="secondary" style={{ marginTop: 0 }}>
                {t('browserPolicy.hardHint')}
              </Typography.Paragraph>
              <Space wrap size={tokens.space[2]} data-zk="hard-forbidden">
                {policy.hardForbidden.map((item) => (
                  <Tag key={item} style={{ fontFamily: tokens.font.familyMono }}>
                    {item}
                  </Tag>
                ))}
              </Space>
            </Card>
          </Space>
        </>
      )}
    </AdminPage>
  )
}
