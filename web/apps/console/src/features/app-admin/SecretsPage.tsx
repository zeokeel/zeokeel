import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { SecretListOutput, SecretPurpose, SecretSetInput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, PageHeader, queryEmpty, RowActions } from '@zeokeel/ui'
import { Button, Card, Form, Input, Modal, Select, Table, Typography } from 'antd'
import { useState } from 'react'
import { useParams } from 'react-router'
import { idem, useAction } from '../../shared/useAction.ts'
import { isSecretName } from './adminLogic.ts'

/**
 * /apps/:app/admin/secrets：应用密钥（<app>.secret.list / set / delete，仅界面，第 4.6.2 节）。
 * 列表只有名称；值只写不读，输入框不自动填充、提交后立即清空。
 */
export function SecretsPage() {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [editing, setEditing] = useState<string | 'new' | null>(null)
  const [form] = Form.useForm<SecretSetInput>()
  const key = [app, 'secret.list']
  const q = useQuery({ queryKey: key, queryFn: () => client.call<SecretListOutput>(`${app}.secret.list`) })
  const open = (name: string | 'new') => {
    const cur = q.data?.items.find((s) => s.name === name)
    form.setFieldsValue({ name: name === 'new' ? '' : name, purpose: cur?.purpose ?? 'webhook', value: '' })
    setEditing(name)
  }
  const save = async () => {
    const v = await form.validateFields()
    const ok = await run(async () => {
      const input: SecretSetInput = { name: v.name, purpose: v.purpose, value: v.value }
      await client.call(`${app}.secret.set`, { ...input }, idem())
    })
    form.resetFields()
    if (ok) {
      setEditing(null)
      void message.success(t('ops.saved'))
      await qc.invalidateQueries({ queryKey: key })
    }
  }
  return (
    <div data-page="studio-secrets">
      <PageHeader title={t('secrets.title')} />
      <Card
        title={t('secrets.title')}
        extra={
          <Button type="primary" onClick={() => open('new')}>
            {t('secrets.set')}
          </Button>
        }
      >
        <Typography.Paragraph type="secondary">{t('secrets.intro')}</Typography.Paragraph>
        <Table
          rowKey="name"
          size="small"
          loading={q.isPending}
          dataSource={q.data?.items ?? []}
          pagination={false}
          locale={{
            emptyText: queryEmpty(
              q,
              <EmptyState
                size="compact"
                title={t('appAdminEmpty.secrets')}
                description={t('appAdminEmpty.secretsHint')}
              />,
            ),
          }}
          columns={[
            {
              title: t('secrets.name'),
              dataIndex: 'name',
              render: (n: string) => <Typography.Text code>{n}</Typography.Text>,
            },
            {
              title: t('secrets.purpose'),
              dataIndex: 'purpose',
              render: (p: SecretPurpose) => t(`secrets.purposes.${p}`),
            },
            { title: t('secrets.updatedAt'), dataIndex: 'updatedAt' },
            {
              title: t('ops.actions'),
              key: 'ops',
              render: (_: unknown, s: { name: string }) => (
                <RowActions
                  actions={[
                    {
                      key: 'replace',
                      label: t('secrets.replace'),
                      action: 'secret-replace',
                      onClick: () => open(s.name),
                    },
                    {
                      key: 'delete',
                      label: t('ops.delete'),
                      action: 'secret-delete',
                      danger: true,
                      disabled: busy,
                      confirm: { title: t('secrets.deleteConfirm') },
                      onClick: () =>
                        void run(async () => {
                          await client.call(`${app}.secret.delete`, { name: s.name }, idem())
                          await qc.invalidateQueries({ queryKey: key })
                        }),
                    },
                  ]}
                />
              ),
            },
          ]}
        />
        <Modal
          okText={t('common.save')}
          open={editing !== null}
          title={editing === 'new' ? t('secrets.set') : t('secrets.replace')}
          onCancel={() => {
            form.resetFields()
            setEditing(null)
          }}
          onOk={() => void save()}
          confirmLoading={busy}
          destroyOnHidden
        >
          <Form form={form} layout="vertical" autoComplete="off">
            <Form.Item
              name="name"
              label={t('secrets.name')}
              rules={[
                { required: true },
                {
                  validator: (_r, v: string) =>
                    !v || isSecretName(v) ? Promise.resolve() : Promise.reject(new Error(t('secrets.nameInvalid'))),
                },
              ]}
            >
              <Input disabled={editing !== 'new'} />
            </Form.Item>
            <Form.Item name="purpose" label={t('secrets.purpose')} rules={[{ required: true }]}>
              <Select
                options={(['webhook', 'connector', 'inbound'] as const).map((p) => ({
                  value: p,
                  label: t(`secrets.purposes.${p}`),
                }))}
              />
            </Form.Item>
            <Form.Item name="value" label={t('secrets.value')} rules={[{ required: true }]}>
              <Input.Password autoComplete="new-password" visibilityToggle={false} />
            </Form.Item>
          </Form>
        </Modal>
      </Card>
    </div>
  )
}
