import { useQuery, useQueryClient } from '@tanstack/react-query'
import type {
  ApiToken,
  ApiTokenCreateOutput,
  ApiTokenListOutput,
  AppItemV2,
  MePermissions,
  TokenLevel,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, usePermissionSet } from '@zeokeel/renderer'
import { ErrorState, PageHeader } from '@zeokeel/ui'
import { Alert, Button, Card, Form, Input, Modal, Select, Space } from 'antd'
import { useState } from 'react'
import { ApiTokenTable, type ScopeApp, TokenCreatedView, TokenScopeFields } from '../../shared/ApiTokenParts.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { appAccessOf } from '../../shared/workbenchLogic.ts'
import { expiryOptions, sortTokens, type TokenForm, tokenFormInput, tokenFormProblem } from './apiTokens.ts'

const KEY = ['platform.token.list', 'me']
const MAX_DAYS = 365

/**
 * 用于 "我的 API 令牌" 的应用：本人在正式版有角色的应用；负责人、开发者、业务管理员可授予管理级别
 * （令牌 scope app:<key>:admin，第 8.3.1 节；按 platform.me.permissions.apps[]，ADR-232）。
 */
export function scopeApps(
  items: ReadonlyArray<Pick<AppItemV2, 'key' | 'name' | 'status' | 'myAccess' | 'branding'>>,
  perms?: MePermissions,
): ScopeApp[] {
  return items
    .filter((a) => a.status === 'active' && a.myAccess?.prod)
    .map((a) => {
      const access = appAccessOf(a, perms)
      return {
        key: a.key,
        name: a.branding?.title || a.name || a.key,
        max: access.develop || access.manage ? 'admin' : 'write',
      }
    })
}

/** /me/api-tokens：个人访问令牌（platform.token.list / create / revoke；ADR-080）。 */
export function ApiTokensPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [creating, setCreating] = useState(false)
  const [created, setCreated] = useState<ApiTokenCreateOutput | null>(null)
  const [form] = Form.useForm<TokenForm>()
  const list = useQuery({
    queryKey: KEY,
    queryFn: ({ signal }) => client.call<ApiTokenListOutput>('platform.token.list', {}, { signal }),
  })
  const apps = useQuery({
    queryKey: ['platform.app.list', 'tokens'],
    queryFn: ({ signal }) => client.call<{ items: AppItemV2[] }>('platform.app.list', {}, { signal }),
  })
  const perms = usePermissionSet()
  const choices = scopeApps(apps.data?.items ?? [], perms)
  const names = new Map(choices.map((a) => [a.key, a.name]))
  const refresh = () => qc.invalidateQueries({ queryKey: KEY })
  const initial: TokenForm = {
    expiresInDays: 90,
    platform: 'none',
    apps: Object.fromEntries(choices.map((a) => [a.key, 'none' as TokenLevel])),
  }

  const create = async () => {
    const v = await form.validateFields()
    if (tokenFormProblem(v)) {
      void message.error(t('apiToken.noScope'))
      return
    }
    await run(async () => {
      setCreated(await client.call<ApiTokenCreateOutput>('platform.token.create', { ...tokenFormInput(v) }, idem()))
      setCreating(false)
      form.resetFields()
      await refresh()
    })
  }
  const revoke = (x: ApiToken) =>
    void run(async () => {
      await client.call('platform.token.revoke', { id: x.id }, idem())
      void message.success(t('apiToken.revoked'))
      await refresh()
    })

  return (
    <div data-zk="api-tokens">
      <PageHeader
        title={t('apiToken.title')}
        description={t('apiToken.intro')}
        actions={
          <Button type="primary" onClick={() => setCreating(true)} data-action="token-new">
            {t('apiToken.create')}
          </Button>
        }
      />
      <Card>
        {/* 出错且没有已加载的数据时只显示错误与重试，不显示空状态（ADR-130） */}
        {list.error && list.data === undefined ? (
          <ErrorState error={list.error} onRetry={() => void list.refetch()} />
        ) : (
          <ApiTokenTable
            items={sortTokens(list.data?.items ?? [])}
            appName={(k) => names.get(k) ?? k}
            busy={busy}
            loading={list.isPending}
            onRevoke={revoke}
          />
        )}
      </Card>
      <Modal
        open={creating}
        title={t('apiToken.create')}
        onCancel={() => setCreating(false)}
        onOk={() => void create()}
        okText={t('apiToken.createOk')}
        confirmLoading={busy}
        destroyOnHidden
      >
        <Form form={form} layout="vertical" initialValues={initial} preserve={false}>
          <Form.Item name="name" label={t('apiToken.name')} rules={[{ required: true, whitespace: true, max: 100 }]}>
            <Input placeholder={t('apiToken.namePlaceholder')} />
          </Form.Item>
          <Form.Item name="expiresInDays" label={t('apiToken.expires')} rules={[{ required: true }]}>
            <Select
              aria-label={t('apiToken.expires')}
              options={expiryOptions(MAX_DAYS).map((d) => ({ value: d, label: t('apiToken.days', { count: d }) }))}
            />
          </Form.Item>
          <TokenScopeFields apps={choices} />
          <Space>
            <Alert type="info" showIcon title={t('apiToken.permissionNote')} />
          </Space>
        </Form>
      </Modal>
      <Modal
        open={created !== null}
        title={t('apiToken.createdTitle')}
        onCancel={() => setCreated(null)}
        onOk={() => setCreated(null)}
        okText={t('apiToken.done')}
        cancelButtonProps={{ style: { display: 'none' } }}
        destroyOnHidden
        width={640}
      >
        {created && <TokenCreatedView token={created.token} site={window.location.origin} scopes={created.scopes} />}
      </Modal>
    </div>
  )
}
