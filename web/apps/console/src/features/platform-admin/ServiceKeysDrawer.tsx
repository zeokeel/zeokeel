import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { ApiToken, ApiTokenCreateOutput, ApiTokenListOutput, TokenLevel } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ErrorState, tokens } from '@zeokeel/ui'
import { Alert, Button, Card, Drawer, Form, Input, Select, Space, Typography } from 'antd'
import { useState } from 'react'
import { ApiTokenTable, type ScopeApp, TokenCreatedView, TokenScopeFields } from '../../shared/ApiTokenParts.tsx'
import { useApps } from '../../shared/apps.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { expiryOptions, sortTokens, type TokenForm, tokenFormInput, tokenFormProblem } from '../me/apiTokens.ts'

const SERVICE_MAX_DAYS = 730

/** 服务账号的 API 密钥（platform.token.list {clientId} / service.create / revoke；ADR-080）。 */
export function ServiceKeysDrawer({
  clientId,
  name,
  onClose,
}: {
  clientId: string
  name: string
  onClose: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const apps = useApps()
  const { busy, run, message } = useAction()
  const [created, setCreated] = useState<ApiTokenCreateOutput | null>(null)
  const [form] = Form.useForm<TokenForm>()
  const key = ['platform.token.list', 'client', clientId]
  const list = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => client.call<ApiTokenListOutput>('platform.token.list', { clientId }, { signal }),
  })
  const choices: ScopeApp[] = (apps.data ?? [])
    .filter((a) => a.status === 'active')
    .map((a) => ({ key: a.key, name: a.name || a.key, max: 'admin' }))
  const names = new Map(choices.map((a) => [a.key, a.name]))
  const refresh = () => qc.invalidateQueries({ queryKey: key })
  const create = async () => {
    const v = await form.validateFields()
    if (tokenFormProblem(v)) {
      void message.error(t('apiToken.noScope'))
      return
    }
    await run(async () => {
      setCreated(
        await client.call<ApiTokenCreateOutput>(
          'platform.token.service.create',
          { ...tokenFormInput(v, clientId) },
          idem(),
        ),
      )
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
    <Drawer open width={760} title={t('serviceKey.title', { name })} onClose={onClose} destroyOnHidden>
      <Space orientation="vertical" size="large" style={{ width: '100%' }} data-zk="service-keys">
        <Typography.Paragraph type="secondary">{t('serviceKey.intro')}</Typography.Paragraph>
        {created ? (
          <Card title={t('apiToken.createdTitle')}>
            <TokenCreatedView token={created.token} site={window.location.origin} scopes={created.scopes} />
            <Button type="primary" style={{ marginTop: tokens.space[3] }} onClick={() => setCreated(null)}>
              {t('apiToken.done')}
            </Button>
          </Card>
        ) : (
          <Card title={t('serviceKey.create')}>
            <Form
              form={form}
              layout="vertical"
              initialValues={{
                expiresInDays: 365,
                platform: 'none',
                apps: Object.fromEntries(choices.map((a) => [a.key, 'none' as TokenLevel])),
              }}
            >
              <Form.Item
                name="name"
                label={t('apiToken.name')}
                rules={[{ required: true, whitespace: true, max: 100 }]}
              >
                <Input placeholder={t('serviceKey.namePlaceholder')} />
              </Form.Item>
              <Form.Item name="expiresInDays" label={t('apiToken.expires')} rules={[{ required: true }]}>
                <Select
                  aria-label={t('apiToken.expires')}
                  options={expiryOptions(SERVICE_MAX_DAYS).map((d) => ({
                    value: d,
                    label: t('apiToken.days', { count: d }),
                  }))}
                />
              </Form.Item>
              <TokenScopeFields apps={choices} />
              <Alert type="info" showIcon title={t('serviceKey.note')} style={{ marginBottom: tokens.space[4] }} />
              <Button type="primary" loading={busy} onClick={() => void create()} data-action="service-key-create">
                {t('serviceKey.createOk')}
              </Button>
            </Form>
          </Card>
        )}
        <Card title={t('serviceKey.list')}>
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
      </Space>
    </Drawer>
  )
}
