import { useQueryClient } from '@tanstack/react-query'
import type { DepartmentCreateInput, DepartmentUpdateWithSupervisor } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useUserNames } from '@zeokeel/renderer'
import { EmptyState, queryEmpty, RowActions, StatusTag } from '@zeokeel/ui'
import { Button, Card, Form, Input, InputNumber, Modal, Space, Switch, Table, Tag } from 'antd'
import { useState } from 'react'
import { DepartmentSelect, ORG_TREE_KEY, UserSearchSelect, useOrgTree } from '../../shared/pickers.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { AdminPage } from './AdminPage.tsx'
import { AdminScopeBanner } from './AdminScopeBanner.tsx'
import { canAddUnder, canManageDept, useAdminScope } from './adminScope.ts'
import { type DeptRow, departmentTreeRows } from './tree.ts'

type Dialog = { mode: 'create'; parentId?: string } | { mode: 'edit'; dept: DeptRow } | { mode: 'move'; dept: DeptRow }

interface DeptFormValues {
  name: string
  code?: string
  leaderId?: string
  supervisorId?: string
  sort?: number
  parentId?: string
}

/** 部门的分管领导（platform.org.tree 新增的 supervisorId；旧后端没有该字段）。 */
const supervisorOf = (d: object): string | null | undefined => (d as { supervisorId?: string | null }).supervisorId

/** 编辑对话框中已选负责人与分管领导的显示名。 */
function dialogLabels(dialog: Dialog | undefined, nameOf: (id: string | null | undefined) => string) {
  if (dialog?.mode !== 'edit') return {}
  return { leader: nameOf(dialog.dept.leaderId), supervisor: nameOf(supervisorOf(dialog.dept)) }
}

/** /admin/departments：部门管理（platform.org.tree、platform.department.create / update / move / archive）。 */
export function DepartmentsPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [includeArchived, setIncludeArchived] = useState(false)
  const [dialog, setDialog] = useState<Dialog>()
  const [form] = Form.useForm<DeptFormValues>()
  const tree = useOrgTree(includeArchived)
  const people = (tree.data?.departments ?? []).flatMap((d) => [d.leaderId, supervisorOf(d)])
  const nameOf = useUserNames(people)
  const leaderLabel = dialogLabels(dialog, nameOf)
  // 分级管理员（ADR-096）：只能在范围内新建，不能修改范围根与范围外的部门
  const scope = useAdminScope()
  const isCompany = (id: string) => tree.data?.departments.find((x) => x.id === id)?.isCompany === true

  const done = async () => {
    void message.success(t('admin.saved'))
    setDialog(undefined)
    await qc.invalidateQueries({ queryKey: [ORG_TREE_KEY] })
  }

  const open = (d: Dialog) => {
    setDialog(d)
    form.resetFields()
    if (d.mode === 'create') form.setFieldsValue({ parentId: d.parentId, sort: 0 })
    else if (d.mode === 'edit')
      form.setFieldsValue({
        name: d.dept.name,
        code: d.dept.code ?? '',
        leaderId: d.dept.leaderId ?? undefined,
        supervisorId: supervisorOf(d.dept) ?? undefined,
        sort: d.dept.sort,
      })
    else form.setFieldsValue({ parentId: d.dept.parentId ?? undefined })
  }

  const submit = async () => {
    const v = await form.validateFields()
    if (!dialog) return
    void run(async () => {
      if (dialog.mode === 'create') {
        const input: DepartmentCreateInput = { name: v.name.trim(), sort: v.sort ?? 0 }
        if (v.parentId) input.parentId = v.parentId
        if (v.code?.trim()) input.code = v.code.trim()
        if (v.leaderId) input.leaderId = v.leaderId
        const out = await client.call<{ id?: string } | undefined>('platform.department.create', { ...input }, idem())
        if (v.supervisorId && out?.id)
          await client.call('platform.department.update', { id: out.id, supervisorId: v.supervisorId }, idem())
      } else if (dialog.mode === 'edit') {
        const input: DepartmentUpdateWithSupervisor = {
          id: dialog.dept.id,
          name: v.name.trim(),
          code: v.code?.trim() ? v.code.trim() : null,
          leaderId: v.leaderId ?? null,
          sort: v.sort ?? 0,
        }
        // 分管领导（ADR-070）：只在改动时提交，兼容尚未支持该参数的后端
        const sup = v.supervisorId ?? null
        if (sup !== (supervisorOf(dialog.dept) ?? null)) input.supervisorId = sup
        await client.call('platform.department.update', { ...input }, idem())
      } else {
        await client.call('platform.department.move', { id: dialog.dept.id, parentId: v.parentId ?? null }, idem())
      }
      await done()
    })
  }

  const archive = (d: DeptRow) =>
    void run(async () => {
      await client.call('platform.department.archive', { id: d.id }, idem())
      await done()
    })

  return (
    <AdminPage
      title={t('admin.departments')}
      actions={
        <Space>
          <Switch
            checked={includeArchived}
            onChange={setIncludeArchived}
            aria-label={t('admin.dept.includeArchived')}
          />
          {t('admin.dept.includeArchived')}
          {!scope && (
            <Button type="primary" onClick={() => open({ mode: 'create' })}>
              {t('adminEmpty.createDepartment')}
            </Button>
          )}
        </Space>
      }
    >
      <AdminScopeBanner />
      <Card>
        <Table<DeptRow>
          // 部门树加载完成后重新挂载，defaultExpandAllRows 才会展开全部部门
          key={tree.data ? 'ready' : 'loading'}
          size="middle"
          loading={tree.isPending}
          dataSource={departmentTreeRows(tree.data?.departments ?? [])}
          pagination={false}
          locale={{
            emptyText: queryEmpty(
              tree,
              <EmptyState
                size="compact"
                title={t('adminEmpty.departments')}
                description={t('adminEmpty.departmentsHint')}
                action={
                  <Button type="link" data-action="empty-create-department" onClick={() => open({ mode: 'create' })}>
                    {t('adminEmpty.createDepartment')}
                  </Button>
                }
              />,
            ),
          }}
          expandable={{ defaultExpandAllRows: true }}
          columns={[
            {
              key: 'name',
              title: t('admin.dept.name'),
              render: (_, d) => (
                <>
                  {d.name} {isCompany(d.id) && <StatusTag tone="processing">{t('company.tag')}</StatusTag>}
                  {d.status !== 'active' && <Tag>{t('admin.dept.archived')}</Tag>}
                </>
              ),
            },
            { key: 'code', title: t('admin.dept.code'), render: (_, d) => d.code ?? '' },
            {
              key: 'leader',
              title: t('supervisor.leader'),
              render: (_, d) => (d.leaderId ? nameOf(d.leaderId) : t('supervisor.none')),
            },
            {
              key: 'supervisor',
              title: t('supervisor.label'),
              render: (_, d) => {
                const s = supervisorOf(d)
                return s ? nameOf(s) : t('supervisor.none')
              },
            },
            { key: 'sort', title: t('admin.dept.sort'), dataIndex: 'sort', width: 80 },
            {
              key: 'actions',
              title: t('admin.actions'),
              render: (_, d) =>
                d.status === 'active' && (
                  <RowActions
                    actions={[
                      {
                        key: 'edit',
                        label: t('admin.edit'),
                        action: 'dept-edit',
                        hidden: !canManageDept(scope, d.id),
                        onClick: () => open({ mode: 'edit', dept: d }),
                      },
                      {
                        key: 'addChild',
                        label: t('admin.dept.addChild'),
                        action: 'dept-add-child',
                        hidden: !canAddUnder(scope, d.id),
                        onClick: () => open({ mode: 'create', parentId: d.id }),
                      },
                      {
                        key: 'move',
                        label: t('admin.dept.move'),
                        action: 'dept-move',
                        hidden: !canManageDept(scope, d.id),
                        onClick: () => open({ mode: 'move', dept: d }),
                      },
                      {
                        key: 'archive',
                        label: t('admin.dept.archive'),
                        action: 'dept-archive',
                        danger: true,
                        hidden: !canManageDept(scope, d.id),
                        confirm: { title: t('admin.dept.archiveConfirm') },
                        onClick: () => archive(d),
                      },
                    ]}
                  />
                ),
            },
          ]}
        />
        <Modal
          open={dialog !== undefined}
          title={
            dialog?.mode === 'move'
              ? t('admin.dept.move')
              : dialog?.mode === 'edit'
                ? t('admin.edit')
                : t('adminEmpty.createDepartment')
          }
          onCancel={() => setDialog(undefined)}
          onOk={() => void submit()}
          okText={t('common.save')}
          cancelText={t('common.cancel')}
          okButtonProps={{ loading: busy }}
          forceRender
        >
          <Form form={form} layout="vertical">
            {dialog?.mode !== 'edit' && (
              <Form.Item name="parentId" label={t('admin.dept.parent')}>
                <DepartmentSelect
                  allowClear={!scope}
                  placeholder={t('admin.dept.root')}
                  {...(dialog?.mode === 'move' ? { exclude: dialog.dept.id } : {})}
                  {...(scope ? { allowed: scope.depts } : {})}
                />
              </Form.Item>
            )}
            {dialog?.mode !== 'move' && (
              <>
                <Form.Item
                  name="name"
                  label={t('admin.dept.name')}
                  rules={[{ required: true, whitespace: true, max: 100 }]}
                >
                  <Input />
                </Form.Item>
                <Form.Item name="code" label={t('admin.dept.code')} rules={[{ max: 64 }]}>
                  <Input />
                </Form.Item>
                <Form.Item name="leaderId" label={t('admin.dept.leader')}>
                  <UserSearchSelect {...(leaderLabel.leader ? { initialLabel: leaderLabel.leader } : {})} />
                </Form.Item>
                <Form.Item name="supervisorId" label={t('supervisor.label')} extra={t('supervisor.hint')}>
                  <UserSearchSelect {...(leaderLabel.supervisor ? { initialLabel: leaderLabel.supervisor } : {})} />
                </Form.Item>
                <Form.Item name="sort" label={t('admin.dept.sort')}>
                  <InputNumber precision={0} />
                </Form.Item>
              </>
            )}
          </Form>
        </Modal>
      </Card>
    </AdminPage>
  )
}
