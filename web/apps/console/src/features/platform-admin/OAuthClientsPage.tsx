import { useQuery, useQueryClient } from '@tanstack/react-query'
import type {
  ClientPolicyGetOutput,
  McpStage,
  OAuthClientCreateOutput,
  OAuthClientItem,
  OAuthClientListOutput,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, queryEmpty, RowActions, StatusTag, useDateTimeFormat } from '@zeokeel/ui'
import { Alert, Button, Card, Form, Input, Modal, Select, Switch, Table } from 'antd'
import { useState } from 'react'
import { useApps } from '../../shared/apps.ts'
import { McpAdminCard, useSiteBase } from '../../shared/McpConnect.tsx'
import { SecretOnce } from '../../shared/SecretOnce.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { AdminPage } from './AdminPage.tsx'
import { type OAuthClientForm, oauthClientInput, parseJsonObject, policyInput } from './adminLogic.ts'
import { ServiceKeysDrawer } from './ServiceKeysDrawer.tsx'

const KEY = ['platform.oauth.client.list']
export const STAGES: McpStage[] = ['off', 'readonly', 'write_confirm', 'write']

/** 访问策略对话框（platform.oauth.client.policy.get / update，第 10.9.3 节）。 */
function PolicyDialog({ clientId, onClose }: { clientId: string; onClose: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const apps = useApps()
  const { busy, run, message } = useAction()
  const [form] = Form.useForm<{ apps: string[]; maxStage: McpStage }>()
  const q = useQuery({
    queryKey: ['platform.oauth.client.policy.get', clientId],
    queryFn: async () =>
      (await client.call<ClientPolicyGetOutput>('platform.oauth.client.policy.get', { clientId })).policies[clientId] ??
      null,
  })
  const save = async (clear: boolean) => {
    const v = clear ? null : await form.validateFields()
    if (
      await run(async () => {
        await client.call('platform.oauth.client.policy.update', { ...policyInput(clientId, v) }, idem())
      })
    ) {
      void message.success(t('ops.saved'))
      onClose()
    }
  }
  return (
    <Modal
      open
      title={t('oauthClient.policy')}
      onCancel={onClose}
      footer={[
        <Button key="clear" danger disabled={busy} onClick={() => void save(true)}>
          {t('oauthClient.clearPolicy')}
        </Button>,
        <Button key="ok" type="primary" loading={busy} onClick={() => void save(false)}>
          {t('common.save')}
        </Button>,
      ]}
    >
      {q.error && <Alert type="error" showIcon title={errorText(t, q.error)} />}
      {q.isSuccess && (
        <Form
          form={form}
          layout="vertical"
          initialValues={{ apps: q.data?.apps ?? [], maxStage: q.data?.maxStage ?? 'readonly' }}
        >
          <Form.Item name="apps" label={t('oauthClient.policyApps')}>
            <Select mode="multiple" options={(apps.data ?? []).map((a) => ({ value: a.key, label: a.name }))} />
          </Form.Item>
          <Form.Item name="maxStage" label={t('oauthClient.maxStage')} rules={[{ required: true }]}>
            <Select options={STAGES.map((s) => ({ value: s, label: t(`stage.${s}`) }))} />
          </Form.Item>
        </Form>
      )}
    </Modal>
  )
}

/** /admin/oauth-clients：OAuth 客户端与服务账号（platform.oauth.client.*，第 9.3、9.5 节）。 */
export function OAuthClientsPage() {
  const { t } = useTranslation()
  const df = useDateTimeFormat()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run } = useAction()
  const [creating, setCreating] = useState(false)
  const [created, setCreated] = useState<OAuthClientCreateOutput | null>(null)
  const [policyOf, setPolicyOf] = useState<string | null>(null)
  const [keysOf, setKeysOf] = useState<OAuthClientItem | null>(null)
  const [form] = Form.useForm<OAuthClientForm>()
  const kind = Form.useWatch('kind', form)
  const base = useSiteBase()
  const q = useQuery({ queryKey: KEY, queryFn: () => client.call<OAuthClientListOutput>('platform.oauth.client.list') })
  const refresh = () => qc.invalidateQueries({ queryKey: KEY })

  const create = async () => {
    const v = await form.validateFields()
    await run(async () => {
      setCreated(
        await client.call<OAuthClientCreateOutput>('platform.oauth.client.create', { ...oauthClientInput(v) }, idem()),
      )
      setCreating(false)
      form.resetFields()
      await refresh()
    })
  }

  return (
    <AdminPage
      title={t('oauthClient.title')}
      description={t('oauthClient.subtitle')}
      actions={
        <Button type="primary" onClick={() => setCreating(true)}>
          {t('oauthClient.createService')}
        </Button>
      }
    >
      <McpAdminCard base={base} />
      <Card>
        <Table<OAuthClientItem>
          rowKey="id"
          loading={q.isPending}
          locale={{ emptyText: queryEmpty(q, undefined) }}
          dataSource={q.data?.items ?? []}
          pagination={false}
          columns={[
            { title: t('ops.name'), dataIndex: 'name' },
            { title: t('oauthClient.clientId'), dataIndex: 'id', ellipsis: true },
            {
              title: t('oauthClient.kind'),
              dataIndex: 'kind',
              render: (k: string) => t(`oauthClient.kinds.${k}`, { defaultValue: k }),
            },
            {
              title: t('oauthClient.authMethod'),
              dataIndex: 'tokenEndpointAuthMethod',
              render: (m: string) => (
                <span data-zk="oauth-auth-method" style={{ whiteSpace: 'nowrap' }}>
                  {t(`oauthClient.authMethods.${m}`, { defaultValue: m })}
                </span>
              ),
            },
            {
              title: t('ops.createdAt'),
              dataIndex: 'createdAt',
              render: (v: string) => df.dateTime(v),
            },
            {
              title: t('ops.status'),
              dataIndex: 'status',
              render: (s: string) =>
                s === 'revoked' ? (
                  <StatusTag tone="error">{t('oauthClient.revoked')}</StatusTag>
                ) : (
                  <StatusTag tone="success">{t('oauthClient.active')}</StatusTag>
                ),
            },
            {
              title: t('ops.actions'),
              key: 'ops',
              render: (_: unknown, c) => (
                <RowActions
                  inline={2}
                  actions={[
                    {
                      key: 'policy',
                      label: t('oauthClient.policy'),
                      action: 'client-policy',
                      onClick: () => setPolicyOf(c.id),
                    },
                    {
                      key: 'keys',
                      label: t('serviceKey.open'),
                      action: 'service-keys',
                      hidden: c.kind !== 'service' || c.status === 'revoked',
                      onClick: () => setKeysOf(c),
                    },
                    {
                      key: 'revoke',
                      label: t('oauthClient.revoke'),
                      action: 'client-revoke',
                      hidden: c.status === 'revoked' || c.kind === 'first_party',
                      danger: true,
                      disabled: busy,
                      confirm: { title: t('oauthClient.revokeConfirm') },
                      onClick: () =>
                        void run(async () => {
                          await client.call('platform.oauth.client.revoke', { id: c.id }, idem())
                          await refresh()
                        }),
                    },
                  ]}
                />
              ),
            },
          ]}
        />
        <Modal
          okText={t('common.create')}
          open={creating}
          title={t('oauthClient.createService')}
          onCancel={() => setCreating(false)}
          onOk={() => void create()}
          confirmLoading={busy}
        >
          <Form form={form} layout="vertical" initialValues={{ kind: 'service' }}>
            <Form.Item name="name" label={t('ops.name')} rules={[{ required: true, max: 200 }]}>
              <Input />
            </Form.Item>
            <Form.Item name="kind" label={t('oauthClient.kind')}>
              <Select
                options={(['service', 'registered'] as const).map((k) => ({
                  value: k,
                  label: t(`oauthClient.kinds.${k}`),
                }))}
              />
            </Form.Item>
            {kind === 'registered' ? (
              <>
                <Form.Item name="redirectUris" label={t('oauthClient.redirectUris')} rules={[{ required: true }]}>
                  <Input.TextArea rows={3} />
                </Form.Item>
                <Form.Item name="confidential" label={t('oauthClient.confidential')} valuePropName="checked">
                  <Switch />
                </Form.Item>
              </>
            ) : (
              <Form.Item
                name="jwks"
                label={t('oauthClient.jwks')}
                extra={t('oauthClient.jwksHint')}
                rules={[
                  {
                    validator: (_r, v?: string) =>
                      !v?.trim() || parseJsonObject(v).ok
                        ? Promise.resolve()
                        : Promise.reject(new Error(t('ops.invalidJson'))),
                  },
                ]}
              >
                <Input.TextArea rows={4} style={{ fontFamily: 'monospace' }} />
              </Form.Item>
            )}
          </Form>
        </Modal>
        {/* 关闭后销毁内容：密钥只显示一次，不能留在隐藏的 DOM 中 */}
        <Modal
          okText={t('common.done')}
          open={created !== null}
          destroyOnHidden
          title={t('oauthClient.createService')}
          onCancel={() => setCreated(null)}
          onOk={() => setCreated(null)}
        >
          {created && (
            <SecretOnce
              items={[
                { label: t('oauthClient.clientId'), value: created.id },
                ...(created.clientSecret ? [{ label: t('oauthClient.secret'), value: created.clientSecret }] : []),
                ...(created.serviceUserId
                  ? [{ label: t('oauthClient.serviceUser'), value: created.serviceUserId }]
                  : []),
              ]}
            />
          )}
        </Modal>
        {policyOf && <PolicyDialog clientId={policyOf} onClose={() => setPolicyOf(null)} />}
        {keysOf && <ServiceKeysDrawer clientId={keysOf.id} name={keysOf.name} onClose={() => setKeysOf(null)} />}
      </Card>
    </AdminPage>
  )
}
