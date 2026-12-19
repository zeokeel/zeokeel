import { useQuery, useQueryClient } from '@tanstack/react-query'
import type {
  FederationListOutput,
  FederationServer,
  FederationServerDetail,
  FederationSyncOutput,
  FederationTool,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import {
  ConfirmButton,
  EmptyState,
  errorText,
  queryEmpty,
  RowActions,
  StatusTag,
  type StatusTone,
  Toolbar,
  tokens,
} from '@zeokeel/ui'
import { Alert, Button, Card, Drawer, Form, Input, Modal, Select, Space, Table, Typography } from 'antd'
import { useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import { DefDiff } from './DefDiff.tsx'
import { type ServerForm, serverArgs, toolState } from './logic.ts'
import { PersonalMcpAdminCard } from './PersonalMcpAdminCard.tsx'

const KEY = 'platform.federation'
const STATE_TONE: Record<string, StatusTone> = {
  pending: 'warning',
  enabled: 'success',
  disabled: 'neutral',
  changed: 'warning',
  unsupported: 'error',
  removed: 'neutral',
}

export function ToolsTable({
  tools,
  selected,
  onSelect,
  onReview,
}: {
  tools: FederationTool[]
  selected: string[]
  onSelect: (names: string[]) => void
  onReview: (t: FederationTool) => void
}) {
  const { t } = useTranslation()
  return (
    <Table<FederationTool>
      rowKey="name"
      size="small"
      pagination={false}
      dataSource={tools}
      rowSelection={{
        selectedRowKeys: selected,
        onChange: (k) => onSelect(k.map(String)),
        getCheckboxProps: (r) => ({ disabled: !!r.unsupportedReason || r.removed }),
      }}
      columns={[
        { title: t('federation.tool'), dataIndex: 'name' },
        { title: t('federation.capability'), dataIndex: 'capabilityId', ellipsis: true },
        { title: t('federation.toolKind'), dataIndex: 'kind', width: 90 },
        { title: t('federation.risk'), dataIndex: 'risk', width: 80 },
        {
          title: t('ops.status'),
          key: 'state',
          render: (_: unknown, r) => {
            const s = toolState(r)
            return (
              <Space orientation="vertical" size={0}>
                <StatusTag tone={STATE_TONE[s] ?? 'neutral'}>{t(`federation.toolState.${s}`)}</StatusTag>
                {r.unsupportedReason && <Typography.Text type="danger">{r.unsupportedReason}</Typography.Text>}
              </Space>
            )
          },
        },
        {
          title: t('ops.actions'),
          key: 'ops',
          render: (_: unknown, r) => (
            <Button size="small" onClick={() => onReview(r)}>
              {t('federation.review')}
            </Button>
          ),
        },
      ]}
    />
  )
}

function ServerDialog({ server, onClose }: { server: FederationServer | 'new'; onClose: (changed: boolean) => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { busy, run, message } = useAction()
  const [form] = Form.useForm<ServerForm>()
  const authType = Form.useWatch('authType', form)
  const isNew = server === 'new'
  const auth = isNew ? undefined : server.auth
  const initial: Partial<ServerForm> = isNew
    ? { kind: 'mcp', authType: 'none' }
    : {
        prefix: server.prefix,
        kind: server.kind,
        title: server.title,
        url: server.url,
        baseUrl: server.baseUrl ?? '',
        authType: auth?.type ?? 'none',
        ...(auth?.type === 'oauth2'
          ? {
              authorizationEndpoint: auth.authorizationEndpoint,
              tokenEndpoint: auth.tokenEndpoint,
              clientId: auth.clientId,
              scopes: (auth.scopes ?? []).join(' '),
            }
          : {}),
        ...(auth?.type === 'apikey'
          ? { keyIn: auth.in, keyName: auth.name, scheme: auth.scheme ?? '', per: auth.per }
          : {}),
      }
  const per = Form.useWatch('per', form)
  const save = async () => {
    const v = await form.validateFields()
    const ok = await run(async () => {
      if (isNew) {
        await client.call('platform.federation.register', { prefix: v.prefix, kind: v.kind, ...serverArgs(v) }, idem())
      } else {
        const r = await client.call<{ resetApprovals?: boolean }>(
          'platform.federation.update',
          { id: server.id, ...serverArgs(v) },
          idem(),
        )
        if (r?.resetApprovals) void message.warning(t('federation.resetApprovals'))
      }
    })
    if (ok) onClose(true)
  }
  return (
    <Modal
      okText={t(isNew ? 'common.create' : 'common.save')}
      open
      title={t(isNew ? 'federation.register' : 'federation.edit')}
      onCancel={() => onClose(false)}
      onOk={() => void save()}
      confirmLoading={busy}
      width={640}
    >
      <Form form={form} layout="vertical" initialValues={initial} autoComplete="off">
        <Form.Item
          name="prefix"
          label={t('federation.prefix')}
          rules={[{ required: true, pattern: /^[a-z][a-z0-9]{1,15}$/, message: t('federation.prefixInvalid') }]}
        >
          <Input disabled={!isNew} />
        </Form.Item>
        <Form.Item name="kind" label={t('federation.kind')}>
          <Select
            disabled={!isNew}
            options={(['mcp', 'openapi'] as const).map((k) => ({ value: k, label: t(`federation.kinds.${k}`) }))}
          />
        </Form.Item>
        <Form.Item name="title" label={t('ops.name')} rules={[{ required: true, whitespace: true }]}>
          <Input />
        </Form.Item>
        <Form.Item
          name="url"
          label={t('federation.url')}
          extra={isNew ? t('federation.urlHint') : t('federation.urlResetWarning')}
          rules={[{ required: true, type: 'url' }]}
        >
          <Input />
        </Form.Item>
        <Form.Item name="baseUrl" label={t('federation.baseUrl')} rules={[{ type: 'url' }]}>
          <Input />
        </Form.Item>
        <Form.Item name="authType" label={t('federation.auth')}>
          <Select
            options={(['none', 'oauth2', 'apikey'] as const).map((k) => ({
              value: k,
              label: t(`federation.authTypes.${k}`),
            }))}
          />
        </Form.Item>
        {authType === 'oauth2' && (
          <>
            <Form.Item
              name="authorizationEndpoint"
              label={t('federation.authorizationEndpoint')}
              rules={[{ required: true, type: 'url' }]}
            >
              <Input />
            </Form.Item>
            <Form.Item
              name="tokenEndpoint"
              label={t('federation.tokenEndpoint')}
              rules={[{ required: true, type: 'url' }]}
            >
              <Input />
            </Form.Item>
            <Form.Item name="clientId" label={t('federation.clientId')} rules={[{ required: true }]}>
              <Input />
            </Form.Item>
            <Form.Item name="scopes" label={t('federation.scopes')}>
              <Input />
            </Form.Item>
            <Form.Item name="clientSecret" label={t('federation.clientSecret')}>
              <Input.Password autoComplete="new-password" visibilityToggle={false} />
            </Form.Item>
          </>
        )}
        {authType === 'apikey' && (
          <>
            <Form.Item name="keyIn" label={t('federation.keyIn')} initialValue="header">
              <Select
                options={(['header', 'query', 'cookie'] as const).map((k) => ({
                  value: k,
                  label: t(`federation.keyIns.${k}`),
                }))}
              />
            </Form.Item>
            <Form.Item name="keyName" label={t('federation.keyName')} rules={[{ required: true, whitespace: true }]}>
              <Input placeholder="Authorization" />
            </Form.Item>
            <Form.Item name="scheme" label={t('federation.scheme')}>
              <Input placeholder="Bearer" />
            </Form.Item>
            <Form.Item name="per" label={t('federation.per')} initialValue="user">
              <Select
                options={(['user', 'server'] as const).map((k) => ({ value: k, label: t(`federation.pers.${k}`) }))}
              />
            </Form.Item>
            {per === 'server' && (
              <Form.Item
                name="apiKey"
                label={t('federation.apiKey')}
                {...(!isNew && server.apiKeySet ? { extra: t('federation.apiKeySet') } : {})}
              >
                <Input.Password autoComplete="new-password" visibilityToggle={false} />
              </Form.Item>
            )}
          </>
        )}
      </Form>
    </Modal>
  )
}

function ServerDrawer({ id, onClose }: { id: string; onClose: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [selected, setSelected] = useState<string[]>([])
  const [review, setReview] = useState<FederationTool | null>(null)
  const q = useQuery({
    queryKey: [KEY, 'get', id],
    queryFn: () => client.call<FederationServerDetail>('platform.federation.get', { id }),
  })
  const refresh = () => qc.invalidateQueries({ queryKey: [KEY] })
  const tools = (verb: 'approve' | 'disable', names: string[]) =>
    void run(async () => {
      await client.call(`platform.federation.tool.${verb}`, { id, tools: names }, idem())
      setSelected([])
      setReview(null)
      await refresh()
    })
  return (
    <Drawer
      open
      title={q.data ? `${q.data.server.title}（${q.data.server.prefix}）` : ''}
      size="large"
      onClose={onClose}
    >
      {q.error && <Alert type="error" showIcon title={errorText(t, q.error)} />}
      {q.data?.server.syncError && (
        <Alert type="warning" showIcon title={q.data.server.syncError} style={{ marginBottom: tokens.space[3] }} />
      )}
      {/* 批量操作栏：停用（危险，二次确认）在主操作之前，主操作 "批准所选" 在最右（ADR-472） */}
      <Toolbar
        actions={
          <>
            <Button
              loading={busy}
              onClick={() =>
                void run(async () => {
                  const r = await client.call<FederationSyncOutput>('platform.federation.sync', { id }, idem())
                  void message.success(t('federation.synced', { ...r }))
                  await refresh()
                })
              }
            >
              {t('federation.sync')}
            </Button>
            <ConfirmButton
              danger
              disabled={busy || selected.length === 0}
              confirm={{ title: t('federation.disableSelectedConfirm', { count: selected.length }) }}
              onConfirm={() => tools('disable', selected)}
            >
              {t('federation.disableSelected')}
            </ConfirmButton>
            <ConfirmButton
              type="primary"
              disabled={busy || selected.length === 0}
              confirm={{ title: t('federation.approveConfirm') }}
              onConfirm={() => tools('approve', selected)}
            >
              {t('federation.approveSelected')}
            </ConfirmButton>
          </>
        }
      />
      <ToolsTable tools={q.data?.tools ?? []} selected={selected} onSelect={setSelected} onReview={setReview} />
      <Modal
        open={review !== null}
        width={1000}
        title={review ? t('federation.reviewTitle', { name: review.name }) : ''}
        onCancel={() => setReview(null)}
        footer={
          review && [
            <Button key="d" danger disabled={busy} onClick={() => tools('disable', [review.name])}>
              {t('federation.reject')}
            </Button>,
            <ConfirmButton
              key="a"
              type="primary"
              disabled={busy || !!review.unsupportedReason || !!review.removed}
              confirm={{ title: t('federation.approveConfirm') }}
              onConfirm={() => tools('approve', [review.name])}
            >
              {t('federation.approve')}
            </ConfirmButton>,
          ]
        }
      >
        {review && (
          <DefDiff
            approved={review.approvedDef ?? null}
            current={review.currentDef ?? { name: review.name, description: '', inputSchema: {} }}
          />
        )}
      </Modal>
    </Drawer>
  )
}

/** /admin/federation：外部服务（platform.federation.*，第 10.14 节）。 */
export function FederationPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run } = useAction()
  const [editing, setEditing] = useState<FederationServer | 'new' | null>(null)
  const [open, setOpen] = useState<string | null>(null)
  const q = useQuery({
    queryKey: [KEY, 'list'],
    queryFn: () => client.call<FederationListOutput>('platform.federation.list'),
  })
  const refresh = () => qc.invalidateQueries({ queryKey: [KEY] })
  return (
    <>
      <PersonalMcpAdminCard />
      <Card
        title={t('federation.title')}
        extra={
          <Button type="primary" onClick={() => setEditing('new')}>
            {t('federation.register')}
          </Button>
        }
      >
        <Table<FederationServer>
          rowKey="id"
          loading={q.isPending}
          dataSource={q.data?.servers ?? []}
          pagination={false}
          locale={{
            emptyText: queryEmpty(
              q,
              <EmptyState
                size="compact"
                title={t('federationEmpty.title')}
                description={t('federationEmpty.hint')}
                action={
                  <Button type="primary" data-action="empty-register-federation" onClick={() => setEditing('new')}>
                    {t('federation.register')}
                  </Button>
                }
              />,
            ),
          }}
          columns={[
            {
              title: t('ops.name'),
              key: 'title',
              render: (_: unknown, s) => (
                <Button type="link" size="small" onClick={() => setOpen(s.id)}>
                  {s.title}
                </Button>
              ),
            },
            { title: t('federation.prefix'), dataIndex: 'prefix' },
            {
              title: t('federation.kind'),
              dataIndex: 'kind',
              render: (k: string) => t(`federation.kinds.${k}`, { defaultValue: k }),
            },
            { title: t('federation.url'), dataIndex: 'url', ellipsis: true },
            {
              title: t('ops.status'),
              dataIndex: 'status',
              render: (s: string) => (
                <StatusTag tone={s === 'active' ? 'success' : 'neutral'}>
                  {t(`federation.statusName.${s}`, { defaultValue: s })}
                </StatusTag>
              ),
            },
            {
              title: t('federation.tools'),
              key: 'counts',
              render: (_: unknown, s) =>
                t('federation.counts', {
                  pending: s.toolCounts?.pending ?? 0,
                  enabled: s.toolCounts?.enabled ?? 0,
                  changed: s.toolCounts?.changed ?? 0,
                }),
            },
            {
              title: t('federation.syncedAt'),
              dataIndex: 'syncedAt',
              render: (x: string | null) => x ?? t('federation.neverSynced'),
            },
            {
              title: t('ops.actions'),
              key: 'ops',
              render: (_: unknown, s) => (
                <RowActions
                  actions={[
                    { key: 'edit', label: t('ops.edit'), action: 'server-edit', onClick: () => setEditing(s) },
                    s.status === 'active'
                      ? {
                          key: 'disable',
                          label: t('federation.disable'),
                          action: 'server-disable',
                          danger: true,
                          disabled: busy,
                          confirm: { title: t('federation.disableConfirm') },
                          onClick: () =>
                            void run(async () => {
                              await client.call('platform.federation.disable', { id: s.id }, idem())
                              await refresh()
                            }),
                        }
                      : {
                          key: 'enable',
                          label: t('federation.enable'),
                          action: 'server-enable',
                          disabled: busy,
                          onClick: () =>
                            void run(async () => {
                              await client.call('platform.federation.enable', { id: s.id }, idem())
                              await refresh()
                            }),
                        },
                  ]}
                />
              ),
            },
          ]}
        />
        {editing && (
          <ServerDialog
            server={editing}
            onClose={(changed) => {
              setEditing(null)
              if (changed) void refresh()
            }}
          />
        )}
        {open && <ServerDrawer id={open} onClose={() => setOpen(null)} />}
      </Card>
    </>
  )
}
