import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, type IdpItem, type IdpListOutput, type IdpSyncSettings } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, errorText, queryEmpty, RowActions, tokens } from '@zeokeel/ui'
import { App, Button, Card, Form, Input, Modal, Select, Switch, Table, Typography } from 'antd'
import { useEffect, useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import { type IdpForm as IdpFields, idpConfigTemplate, idpInput } from './adminLogic.ts'
import { ImIdpFields } from './ImIdpFields.tsx'
import { IM_KINDS, type ImIdpForm, imIdpForm, imIdpInput, isImKind } from './imIdp.ts'
import { LdapSyncFields } from './LdapSyncFields.tsx'
import { OidcIdpFields } from './OidcIdpFields.tsx'
import { OidcSyncFields } from './OidcSyncFields.tsx'
import { type OidcForm, oidcForm, oidcInput } from './oidcIdp.ts'
import { type LdapForm, ldapForm, ldapInput, type OidcSyncForm, oidcSyncForm, oidcSyncInput } from './org.ts'

export const IDP_LIST_KEY = ['platform.idp.list']
const KEY = IDP_LIST_KEY

interface IdpForm extends IdpFields {
  config: string
  /** kind = ldap 时的结构化表单（目录连接、属性映射、组织同步）。 */
  ldap?: LdapForm
  /** kind = oidc 的结构化表单（ADR-550）。 */
  oidc?: OidcForm
  /** kind = oidc 时企业微信 / 钉钉的组织同步设置。 */
  oidcSync?: OidcSyncForm
  /** kind = wecom | dingtalk | feishu 的结构化表单（ADR-083）。 */
  im?: ImIdpForm
}

/**
 * 单点登录与 LDAP（原 /admin/idp 身份源页，platform.idp.*，第 9.4 节）：并入 "登录方式" 页（ADR-421）。
 * 列出飞书 / 钉钉 / 企业微信之外的身份源，每行可直接开关；三家 IM 在上方各自一行管理，
 * 其 "更多设置" 通过 editId 打开对应身份源的完整设置（消息类别、同步范围等）。
 */
export function LoginMethodsSection({
  hiddenIds = [],
  editId,
  onEditDone,
  onChanged,
}: {
  /** 已在上方各自一行展示的飞书 / 钉钉 / 企业微信身份源，不在列表里重复。 */
  hiddenIds?: readonly string[]
  /** 外部请求编辑的身份源（三家 IM 一行里的 "更多设置"）。 */
  editId?: string | undefined
  onEditDone?: () => void
  /** 保存、删除后通知外层刷新（三家 IM 的用途状态）。 */
  onChanged?: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const { modal } = App.useApp()
  const [editing, setEditing] = useState<IdpItem | 'new' | null>(null)
  const [form] = Form.useForm<IdpForm>()
  const q = useQuery({ queryKey: KEY, queryFn: () => client.call<IdpListOutput>('platform.idp.list') })
  const refresh = async () => {
    await qc.invalidateQueries({ queryKey: KEY })
    onChanged?.()
  }
  const kind = Form.useWatch('kind', form) as IdpFields['kind'] | undefined

  const close = () => {
    setEditing(null)
    onEditDone?.()
  }
  const items = q.data?.items
  const open = (i: IdpItem | 'new') => {
    setEditing(i)
    form.setFieldsValue(
      i === 'new'
        ? {
            name: '',
            kind: 'oidc',
            enabled: true,
            config: JSON.stringify(idpConfigTemplate('oidc'), null, 2),
            secret: '',
            ldap: ldapForm(idpConfigTemplate('ldap') as unknown as Record<string, unknown>, null),
            oidc: oidcForm({}),
            oidcSync: oidcSyncForm(null),
            im: imIdpForm('wecom', {}, null),
          }
        : {
            name: i.name,
            kind: i.kind,
            enabled: i.enabled,
            config: JSON.stringify(i.config, null, 2),
            secret: '',
            ldap: ldapForm(i.config, i.sync),
            oidc: oidcForm(i.kind === 'oidc' ? i.config : {}),
            oidcSync: oidcSyncForm(i.kind === 'oidc' ? i.sync : null),
            im: imIdpForm(isImKind(i.kind) ? i.kind : 'wecom', i.config, isImKind(i.kind) ? i.sync : null),
          },
    )
  }
  const [reopenId, setReopenId] = useState<string | undefined>()
  const reopen = reopenId ? items?.find((i) => i.id === reopenId) : undefined
  // biome-ignore lint/correctness/useExhaustiveDependencies: 只在新建的身份源出现在列表里时打开一次
  useEffect(() => {
    if (reopen) {
      setReopenId(undefined)
      open(reopen)
    }
  }, [reopen?.id])
  // "更多设置"：身份源列表就绪后打开对应的完整设置（只随 editId / 列表变化触发）
  const wanted = editId ? items?.find((i) => i.id === editId) : undefined
  const wantedId = wanted?.id
  // biome-ignore lint/correctness/useExhaustiveDependencies: 只在请求编辑的身份源变化时打开（列表刷新不重置正在编辑的表单）
  useEffect(() => {
    if (wanted) open(wanted)
  }, [wantedId])
  const save = async () => {
    const v = await form.validateFields()
    // LDAP 用结构化表单（保留原配置中表单没有的项）；OIDC 仍编辑 JSON
    let config: Record<string, unknown>
    let sync: IdpSyncSettings | null | undefined
    if (isImKind(v.kind) && v.im) {
      // 企业微信 / 钉钉 / 飞书：结构化表单，密钥为 {"app","contact"}（保留原配置中表单没有的项）
      const original = editing && editing !== 'new' ? editing.config : {}
      const out = imIdpInput(v.kind, { ...imIdpForm(v.kind, original, null), ...v.im }, original)
      config = out.config
      sync = out.sync
      v.secret = out.secret ?? ''
    } else if (v.kind === 'ldap' && v.ldap) {
      const original = editing && editing !== 'new' ? editing.config : {}
      const out = ldapInput({ ...ldapForm(original, null), ...v.ldap }, original)
      config = out.config
      sync = out.sync
    } else {
      // OIDC：结构化表单（ADR-550），保留原配置中表单没有的项
      const original = editing && editing !== 'new' ? editing.config : {}
      config = oidcInput({ ...oidcForm(original), ...v.oidc }, original)
      if (v.oidcSync) sync = oidcSyncInput({ ...oidcSyncForm(null), ...v.oidcSync })
    }
    let createdId: string | undefined
    const ok = await run(async () => {
      if (editing === 'new') {
        const res = await client.call<{ id?: string }>(
          'platform.idp.create',
          { ...idpInput('new', v, config), ...(sync ? { sync } : {}) },
          idem(),
        )
        // 新建 OIDC 后重新打开编辑，显示要到 IdP 登记的回调地址（ADR-550）
        if (v.kind === 'oidc' && typeof res?.id === 'string') createdId = res.id
      } else if (editing) {
        const args: Record<string, unknown> = { ...idpInput(editing.id, v, config) }
        if (sync !== undefined && (sync !== null || editing.sync)) args.sync = sync
        await client.call('platform.idp.update', args, idem())
      }
    })
    if (ok) {
      void message.success(t(createdId ? 'oidcIdp.createdRegister' : 'ops.saved'))
      close()
      await refresh()
      if (createdId) setReopenId(createdId)
    }
  }

  const [toggling, setToggling] = useState<string | undefined>()
  const toggle = async (i: IdpItem, on: boolean) => {
    setToggling(i.id)
    try {
      await client.call('platform.idp.update', { id: i.id, enabled: on }, idem())
      await refresh()
    } catch (e) {
      if (e instanceof ApiError && e.code === 'conflict') {
        modal.warning({ title: t('loginMethods.lastTitle'), content: e.hint ? `${e.message}。${e.hint}` : e.message })
      } else {
        void message.error(errorText(t, e))
      }
    } finally {
      setToggling(undefined)
    }
  }
  const rows = (items ?? []).filter((i) => !hiddenIds.includes(i.id))
  return (
    <section data-zk="login-methods" aria-labelledby="login-methods-title">
      <Card
        title={<span id="login-methods-title">{t('loginMethods.title')}</span>}
        extra={
          <Button onClick={() => open('new')} data-action="login-method-create">
            {t('loginMethods.create')}
          </Button>
        }
      >
        <Typography.Paragraph type="secondary" style={{ marginTop: 0, marginBottom: tokens.space[3] }}>
          {t('loginMethods.hint')}
        </Typography.Paragraph>
        <Table<IdpItem>
          rowKey="id"
          loading={q.isPending}
          scroll={{ x: 'max-content' }}
          dataSource={rows}
          pagination={false}
          locale={{
            emptyText: queryEmpty(
              q,
              <EmptyState size="compact" title={t('loginMethods.empty')} description={t('loginMethods.emptyHint')} />,
            ),
          }}
          columns={[
            { title: t('ops.name'), dataIndex: 'name' },
            {
              title: t('idp.kind'),
              dataIndex: 'kind',
              render: (k: string) => t(`idp.kinds.${k}`, { defaultValue: k }),
            },
            {
              title: t('idp.enabled'),
              dataIndex: 'enabled',
              // 每种登录方式都能直接开关（用户追加 3）；最后一个可用登录方式不能关（ADR-423）
              render: (e: boolean, i) => (
                <Switch
                  size="small"
                  checked={e}
                  loading={toggling === i.id}
                  onChange={(on) => void toggle(i, on)}
                  aria-label={`${i.name} ${t('loginMethods.idpEnabled')}`}
                  data-action="idp-enabled"
                />
              ),
            },
            {
              title: t('idp.hasSecret'),
              dataIndex: 'hasSecret',
              render: (h: boolean) => (h ? t('common.yes') : t('common.no')),
            },
            { title: t('idp.linkedUsers'), dataIndex: 'linkedUsers' },
            {
              title: t('ops.actions'),
              key: 'ops',
              render: (_: unknown, i) => (
                <RowActions
                  actions={[
                    { key: 'edit', label: t('ops.edit'), action: 'idp-edit', onClick: () => open(i) },
                    {
                      key: 'sync',
                      label: t('idp.sync'),
                      action: 'idp-sync',
                      hidden: !i.sync,
                      disabled: busy,
                      onClick: () =>
                        void run(async () => {
                          await client.call('platform.idp.sync', { id: i.id }, idem())
                          void message.success(t('idp.syncStarted'))
                        }),
                    },
                    {
                      key: 'delete',
                      label: t('ops.delete'),
                      action: 'idp-delete',
                      danger: true,
                      confirm: { title: t('ops.confirmDelete') },
                      onClick: () =>
                        void run(async () => {
                          await client.call('platform.idp.delete', { id: i.id }, idem())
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
          okText={t(editing === 'new' ? 'common.create' : 'common.save')}
          open={editing !== null}
          title={editing === 'new' ? t('loginMethods.create') : t('ops.edit')}
          onCancel={close}
          onOk={() => void save()}
          confirmLoading={busy}
          destroyOnHidden
        >
          <Form form={form} layout="vertical">
            <Form.Item name="name" label={t('ops.name')} rules={[{ required: true }]}>
              <Input />
            </Form.Item>
            <Form.Item name="kind" label={t('idp.kind')}>
              <Select
                disabled={editing !== 'new'}
                onChange={(k: IdpFields['kind']) => {
                  form.setFieldValue('config', JSON.stringify(idpConfigTemplate(k), null, 2))
                  if (isImKind(k)) form.setFieldValue('im', imIdpForm(k, {}, null))
                }}
                // 新建只有单点登录与 LDAP：企业微信 / 钉钉 / 飞书在上方各自一行里配置（ADR-421）
                options={(editing === 'new' ? ['oidc', 'ldap'] : [...IM_KINDS, 'oidc', 'ldap']).map((k) => ({
                  value: k,
                  label: t(`idp.kinds.${k}`),
                }))}
              />
            </Form.Item>
            <Form.Item name="enabled" label={t('idp.enabled')} valuePropName="checked">
              <Switch />
            </Form.Item>
            <Form.Item noStyle shouldUpdate={(a, b) => a.kind !== b.kind}>
              {({ getFieldValue }) => {
                const k = getFieldValue('kind') as IdpFields['kind']
                if (isImKind(k))
                  return (
                    <ImIdpFields
                      kind={k}
                      id={editing && editing !== 'new' ? editing.id : undefined}
                      hasSecret={editing !== 'new' && editing?.hasSecret === true}
                    />
                  )
                if (k === 'ldap') return <LdapSyncFields />
                return (
                  <>
                    <OidcIdpFields id={editing && editing !== 'new' ? editing.id : undefined} />
                    <OidcSyncFields />
                  </>
                )
              }}
            </Form.Item>
            <Form.Item
              hidden={isImKind(kind)}
              name="secret"
              label={kind === 'ldap' ? t('ldapSync.password') : t('idp.secret')}
              {...(editing !== 'new' && editing?.hasSecret ? { extra: t('idp.secretKeep') } : {})}
            >
              <Input.Password autoComplete="new-password" />
            </Form.Item>
          </Form>
        </Modal>
      </Card>
    </section>
  )
}
