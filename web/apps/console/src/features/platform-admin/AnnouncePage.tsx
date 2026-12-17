import { useQuery } from '@tanstack/react-query'
import type { AppRoleItem } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { tokens } from '@zeokeel/ui'
import { AutoComplete, Button, Card, Form, Input, Modal, Radio, Select, Typography } from 'antd'
import { useState } from 'react'
import { useApps } from '../../shared/apps.ts'
import { DepartmentSelect, UsersSearchSelect } from '../../shared/pickers.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { AdminPage } from './AdminPage.tsx'
import { type BroadcastForm, type BroadcastScope, broadcastInput, broadcastProblem } from './broadcast.ts'

/** 应用角色选择：读取应用角色列表（需要应用管理权限），读不到时可直接输入角色名。 */
function RoleInput({ app, value, onChange }: { app?: string; value?: string; onChange?: (v: string) => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const roles = useQuery({
    queryKey: [app, 'role.list'],
    enabled: !!app,
    retry: false,
    queryFn: () => client.call<{ roles: AppRoleItem[] }>(`${app}.role.list`),
  })
  return (
    <AutoComplete
      aria-label={t('broadcast.roleName')}
      style={{ minWidth: 200 }}
      value={value ?? ''}
      onChange={(v: string) => onChange?.(v)}
      options={(roles.data?.roles ?? []).map((r) => ({ value: r.name, label: `${r.title}（${r.name}）` }))}
      disabled={!app}
    />
  )
}

/**
 * /admin/announce：发送公告（platform.notification.send，平台管理员，ADR-123）。
 * 发送范围：全体员工（toAll）、部门（toDepartments，含下级部门）、应用角色（toRole）、指定人员（toUsers ≤ 100）。
 * 发送前二次确认；通知同时按各人的通知设置推送到邮件或企业 IM。
 */
export function AnnouncePage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const apps = useApps()
  const { busy, run, message } = useAction()
  const [form] = Form.useForm<BroadcastForm>()
  const [confirming, setConfirming] = useState<BroadcastForm | null>(null)
  const scope = (Form.useWatch('scope', form) ?? 'all') as BroadcastScope
  const roleApp = Form.useWatch('roleApp', form) as string | undefined
  const appOptions = (apps.data ?? [])
    .filter((a) => a.status === 'active')
    .map((a) => ({ value: a.key, label: a.name }))

  const review = () => {
    const f = { scope: 'all' as BroadcastScope, ...form.getFieldsValue(true), title: form.getFieldValue('title') ?? '' }
    const p = broadcastProblem(f)
    if (p) {
      void message.warning(t(`broadcast.problem.${p}`))
      return
    }
    setConfirming(f)
  }
  const send = () =>
    void run(async () => {
      if (!confirming) return
      const out = await client.call<{ sent: number }>('platform.notification.send', broadcastInput(confirming), idem())
      void message.success(t('broadcast.sent', { count: out.sent }))
      setConfirming(null)
      form.resetFields()
    })

  return (
    <AdminPage title={t('broadcast.title')}>
      <Card style={{ maxWidth: tokens.layout.formMaxWidth }}>
        <Typography.Paragraph type="secondary">{t('broadcast.intro')}</Typography.Paragraph>
        <Form form={form} layout="vertical" initialValues={{ scope: 'all' }} data-zk="announce-form">
          <Form.Item name="scope" label={t('broadcast.scope')}>
            <Radio.Group
              optionType="button"
              options={(['all', 'departments', 'role', 'users'] as const).map((s) => ({
                value: s,
                label: t(`broadcast.scopes.${s}`),
              }))}
            />
          </Form.Item>
          {scope === 'departments' && (
            <Form.Item name="departments" label={t('broadcast.departments')} extra={t('broadcast.departmentsHint')}>
              <DepartmentSelect multiple aria-label={t('broadcast.departments')} />
            </Form.Item>
          )}
          {scope === 'role' && (
            <Form.Item label={t('broadcast.role')} style={{ marginBottom: 0 }}>
              <div style={{ display: 'flex', gap: tokens.space[2], flexWrap: 'wrap' }}>
                <Form.Item name="roleApp">
                  <Select
                    aria-label={t('broadcast.roleApp')}
                    placeholder={t('broadcast.roleApp')}
                    style={{ minWidth: 200 }}
                    options={appOptions}
                    onChange={() => form.setFieldValue('roleName', '')}
                  />
                </Form.Item>
                <Form.Item name="roleName">
                  <RoleInput {...(roleApp ? { app: roleApp } : {})} />
                </Form.Item>
              </div>
            </Form.Item>
          )}
          {scope === 'users' && (
            <Form.Item name="users" label={t('broadcast.users')}>
              <UsersSearchSelect aria-label={t('broadcast.users')} placeholder={t('broadcast.usersPlaceholder')} />
            </Form.Item>
          )}
          <Form.Item name="title" label={t('broadcast.noteTitle')} rules={[{ required: true, max: 200 }]}>
            <Input placeholder={t('broadcast.titlePlaceholder')} maxLength={200} showCount />
          </Form.Item>
          <Form.Item name="body" label={t('broadcast.body')} rules={[{ max: 2000 }]}>
            <Input.TextArea placeholder={t('broadcast.bodyPlaceholder')} maxLength={2000} showCount rows={5} />
          </Form.Item>
          <Form.Item name="linkApp" label={t('broadcast.linkApp')}>
            <Select allowClear placeholder={t('broadcast.noApp')} options={appOptions} style={{ maxWidth: 320 }} />
          </Form.Item>
          <Button type="primary" data-action="announce-send" onClick={review}>
            {t('broadcast.send')}
          </Button>
        </Form>
      </Card>
      <Modal
        open={confirming !== null}
        title={t('broadcast.title')}
        okText={t('broadcast.send')}
        confirmLoading={busy}
        onOk={send}
        onCancel={() => setConfirming(null)}
      >
        {confirming && (
          <>
            <Typography.Paragraph>
              {t(`broadcast.confirm.${confirming.scope}`, { count: confirming.users?.length ?? 0 })}
            </Typography.Paragraph>
            <Typography.Paragraph strong style={{ marginBottom: 0 }}>
              {confirming.title.trim()}
            </Typography.Paragraph>
          </>
        )}
      </Modal>
    </AdminPage>
  )
}
