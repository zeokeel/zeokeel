import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { GroupItem, GroupMember } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, errorText, queryEmpty, RowActions, Toolbar, tokens } from '@zeokeel/ui'
import { Alert, Button, Card, Col, Form, Input, List, Modal, Row, Space, Table, Tag, Typography } from 'antd'
import { useState } from 'react'
import { DepartmentSelect, UserSearchSelect } from '../../shared/pickers.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { AdminPage } from './AdminPage.tsx'
import { AdminScopeBanner } from './AdminScopeBanner.tsx'
import { useAdminScope } from './adminScope.ts'

export type { GroupItem, GroupMember } from '@zeokeel/api-client'

/** 用户组表单的值；ownerDeptId 为归属部门（ADR-096）。 */
export interface GroupFormValues {
  name: string
  description: string
  ownerDeptId?: string | undefined
}

/** 编辑表单 → platform.group.update 的输入：只提交变化的字段，说明清空时传 null；没有变化时返回 undefined。 */
export function groupUpdateInput(
  g: GroupItem,
  f: GroupFormValues,
): { id: string; name?: string; description?: string | null; ownerDeptId?: string | null } | undefined {
  const out: { id: string; name?: string; description?: string | null; ownerDeptId?: string | null } = { id: g.id }
  const name = f.name.trim()
  const desc = f.description.trim()
  if (name !== g.name) out.name = name
  if (desc !== (g.description ?? '')) out.description = desc === '' ? null : desc
  // 归属部门（ADR-096）：变化时提交，清空时传 null
  const owner = f.ownerDeptId ?? null
  if (owner !== (g.ownerDeptId ?? null)) out.ownerDeptId = owner
  return Object.keys(out).length > 1 ? out : undefined
}

export function GroupMembersView({
  members,
  onRemove,
}: {
  members: GroupMember[]
  onRemove: (m: GroupMember) => void
}) {
  const { t } = useTranslation()
  return (
    <List
      dataSource={members}
      locale={{ emptyText: <EmptyState size="compact" title={t('adminEmpty.groupMembers')} /> }}
      renderItem={(m) => (
        <List.Item
          key={m.id}
          actions={[
            <RowActions
              key="rm"
              actions={[
                {
                  key: 'remove',
                  label: t('ops.remove'),
                  action: 'group-member-remove',
                  danger: true,
                  confirm: { title: t('groups.removeConfirm') },
                  onClick: () => onRemove(m),
                },
              ]}
            />,
          ]}
        >
          <Space>
            {m.displayName}
            <Typography.Text type="secondary">{m.username}</Typography.Text>
            {m.status !== 'active' && <Tag>{t('groups.disabled')}</Tag>}
          </Space>
        </List.Item>
      )}
    />
  )
}

const KEY = 'platform.group'

/** /admin/groups：用户组（platform.group.list / get / create / update / delete / add_member / remove_member）。 */
export function GroupsPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [query, setQuery] = useState('')
  const [selected, setSelected] = useState<string>()
  const [editing, setEditing] = useState<GroupItem | 'new' | null>(null)
  const [adding, setAdding] = useState<string>()
  const [form] = Form.useForm<GroupFormValues>()
  const scope = useAdminScope()
  const list = useQuery({
    queryKey: [KEY, 'list', query],
    queryFn: () => client.call<{ items: GroupItem[] }>('platform.group.list', { query, limit: 200 }),
  })
  const detail = useQuery({
    queryKey: [KEY, 'get', selected],
    enabled: !!selected,
    queryFn: () => client.call<GroupItem & { members: GroupMember[] }>('platform.group.get', { id: selected }),
  })
  const refresh = () => qc.invalidateQueries({ queryKey: [KEY] })
  const open = (g: GroupItem | 'new') => {
    form.setFieldsValue(
      g === 'new'
        ? { name: '', description: '', ownerDeptId: undefined }
        : { name: g.name, description: g.description ?? '', ownerDeptId: g.ownerDeptId ?? undefined },
    )
    setEditing(g)
  }
  const save = async () => {
    const v = await form.validateFields()
    const ok = await run(async () => {
      if (editing === 'new') {
        const desc = v.description?.trim()
        const g = await client.call<GroupItem>(
          'platform.group.create',
          {
            name: v.name.trim(),
            ...(desc ? { description: desc } : {}),
            ...(v.ownerDeptId ? { ownerDeptId: v.ownerDeptId } : {}),
          },
          idem(),
        )
        setSelected(g.id)
      } else if (editing) {
        const input = groupUpdateInput(editing, {
          name: v.name,
          description: v.description ?? '',
          ownerDeptId: v.ownerDeptId,
        })
        if (input) await client.call('platform.group.update', { ...input }, idem())
      }
    })
    if (ok) {
      setEditing(null)
      void message.success(t('ops.saved'))
      await refresh()
    }
  }
  const members = (verb: 'add_member' | 'remove_member', userIds: string[]) =>
    void run(async () => {
      await client.call(`platform.group.${verb}`, { id: selected, userIds }, idem())
      setAdding(undefined)
      await refresh()
    })
  return (
    <AdminPage
      title={t('groups.title')}
      actions={
        <Button type="primary" onClick={() => open('new')}>
          {t('adminEmpty.createGroup')}
        </Button>
      }
    >
      <AdminScopeBanner />
      <Row gutter={[16, 16]}>
        <Col xs={24} md={12}>
          <Card>
            <Toolbar>
              <Input.Search aria-label={t('ops.search')} allowClear onSearch={(v) => setQuery(v.trim())} />
            </Toolbar>
            <Table<GroupItem>
              rowKey="id"
              size="small"
              loading={list.isPending}
              dataSource={list.data?.items ?? []}
              pagination={false}
              locale={{
                emptyText: queryEmpty(
                  list,
                  <EmptyState
                    size="compact"
                    title={t('adminEmpty.groups')}
                    description={t('adminEmpty.groupsHint')}
                    action={
                      <Button type="link" data-action="empty-create-group" onClick={() => open('new')}>
                        {t('adminEmpty.createGroup')}
                      </Button>
                    }
                  />,
                ),
              }}
              rowSelection={{
                type: 'radio',
                selectedRowKeys: selected ? [selected] : [],
                onChange: (k) => setSelected(String(k[0])),
              }}
              columns={[
                { title: t('ops.name'), dataIndex: 'name' },
                { title: t('groups.description'), dataIndex: 'description', ellipsis: true },
                { title: t('groups.memberCount'), dataIndex: 'memberCount', width: 80 },
                {
                  title: t('ops.actions'),
                  key: 'ops',
                  render: (_: unknown, g) => (
                    <RowActions
                      actions={[
                        { key: 'edit', label: t('ops.edit'), action: 'group-edit', onClick: () => open(g) },
                        {
                          key: 'delete',
                          label: t('ops.delete'),
                          action: 'group-delete',
                          danger: true,
                          disabled: busy,
                          confirm: { title: t('groups.deleteConfirm') },
                          onClick: () =>
                            void run(async () => {
                              await client.call('platform.group.delete', { id: g.id }, idem())
                              if (selected === g.id) setSelected(undefined)
                              await refresh()
                            }),
                        },
                      ]}
                    />
                  ),
                },
              ]}
            />
          </Card>
        </Col>
        <Col xs={24} md={12}>
          <Card
            title={detail.data ? `${t('groups.members')} · ${detail.data.name}` : t('groups.members')}
            extra={
              selected && (
                <Space.Compact>
                  <div style={{ width: tokens.control.width.md }}>
                    <UserSearchSelect
                      value={adding ?? null}
                      onChange={setAdding}
                      placeholder={t('groups.addMembers')}
                      aria-label={t('groups.addMembers')}
                    />
                  </div>
                  <Button disabled={!adding || busy} onClick={() => adding && members('add_member', [adding])}>
                    {t('ops.add')}
                  </Button>
                </Space.Compact>
              )
            }
          >
            {!selected ? (
              <Typography.Text type="secondary">{t('groups.select')}</Typography.Text>
            ) : detail.error ? (
              <Alert type="error" showIcon title={errorText(t, detail.error)} />
            ) : (
              <GroupMembersView
                members={detail.data?.members ?? []}
                onRemove={(m) => members('remove_member', [m.id])}
              />
            )}
          </Card>
        </Col>
        <Modal
          okText={t(editing === 'new' ? 'common.create' : 'common.save')}
          open={editing !== null}
          title={editing === 'new' ? t('adminEmpty.createGroup') : t('ops.edit')}
          onCancel={() => setEditing(null)}
          onOk={() => void save()}
          confirmLoading={busy}
          destroyOnHidden
        >
          <Form form={form} layout="vertical">
            <Form.Item name="name" label={t('ops.name')} rules={[{ required: true, whitespace: true, max: 100 }]}>
              <Input />
            </Form.Item>
            <Form.Item name="description" label={t('groups.description')} rules={[{ max: 500 }]}>
              <Input.TextArea rows={3} />
            </Form.Item>
            <Form.Item
              name="ownerDeptId"
              label={t('orgAdmin.ownerDept')}
              extra={t('orgAdmin.ownerDeptHint')}
              rules={scope ? [{ required: true, message: t('orgAdmin.ownerDept') }] : []}
            >
              <DepartmentSelect allowClear={!scope} {...(scope ? { allowed: scope.depts } : {})} />
            </Form.Item>
          </Form>
        </Modal>
      </Row>
    </AdminPage>
  )
}
