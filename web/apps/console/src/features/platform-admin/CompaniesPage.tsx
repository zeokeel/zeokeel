import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { CompanyInfo, CompanyListOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, errorText, StatusTag } from '@zeokeel/ui'
import { Alert, Button, Card, Form, Input, Modal, Popconfirm, Switch, Table } from 'antd'
import { useState } from 'react'
import { Link } from 'react-router'
import { ORG_TREE_KEY, useOrgTree } from '../../shared/pickers.tsx'
import { idem, useAction } from '../../shared/useAction.ts'
import { AdminPage } from './AdminPage.tsx'
import { companyOfDept } from './adminScope.ts'
import { type DeptRow, departmentTreeRows } from './tree.ts'

const KEY = ['platform.company.list']

/** /admin/companies：把部门标记为公司并维护公司信息（platform.company.list / set，ADR-095）。 */
export function CompaniesPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const tree = useOrgTree()
  const companies = useQuery({ queryKey: KEY, queryFn: () => client.call<CompanyListOutput>('platform.company.list') })
  const [editing, setEditing] = useState<DeptRow>()
  const [form] = Form.useForm<CompanyInfo>()
  const flat = tree.data?.departments ?? []
  const infoOf = (id: string) => companies.data?.items.find((c) => c.id === id)?.info ?? undefined

  const save = (departmentId: string, isCompany: boolean, info?: CompanyInfo) =>
    run(async () => {
      await client.call('platform.company.set', { departmentId, isCompany, ...(info ? { info } : {}) }, idem())
      void message.success(t('company.saved'))
      setEditing(undefined)
      await Promise.all([qc.invalidateQueries({ queryKey: KEY }), qc.invalidateQueries({ queryKey: [ORG_TREE_KEY] })])
    })

  const openInfo = (d: DeptRow) => {
    setEditing(d)
    form.resetFields()
    form.setFieldsValue(infoOf(d.id) ?? {})
  }

  const submitInfo = async () => {
    const v = await form.validateFields()
    if (!editing) return
    const info: CompanyInfo = {}
    for (const k of ['legalName', 'shortName', 'taxId', 'address'] as const) {
      const s = v[k]?.trim()
      if (s) info[k] = s
    }
    void save(editing.id, true, info)
  }

  const error = tree.error ?? companies.error
  return (
    <AdminPage title={t('company.title')} description={t('company.subtitle')}>
      <Card>
        {error && <Alert type="error" showIcon title={errorText(t, error)} />}
        <Table<DeptRow>
          // 部门树加载完成后重新挂载，defaultExpandAllRows 才会展开全部部门
          key={tree.data ? 'ready' : 'loading'}
          size="middle"
          loading={tree.isPending}
          dataSource={departmentTreeRows(flat)}
          pagination={false}
          expandable={{ defaultExpandAllRows: true }}
          locale={{
            emptyText: (
              <EmptyState
                size="compact"
                title={t('company.empty')}
                description={t('company.emptyHint')}
                action={
                  <Link to="/admin/departments">
                    <Button type="primary" data-action="empty-go-departments">
                      {t('company.goDepartments')}
                    </Button>
                  </Link>
                }
              />
            ),
          }}
          columns={[
            {
              key: 'name',
              title: t('admin.dept.name'),
              render: (_, d) => (
                <>
                  {d.name}{' '}
                  {flat.find((x) => x.id === d.id)?.isCompany && (
                    <StatusTag tone="processing">{t('company.tag')}</StatusTag>
                  )}
                </>
              ),
            },
            {
              key: 'company',
              title: t('company.belongsTo'),
              render: (_, d) => companyOfDept(flat, d.id)?.name ?? t('company.none'),
            },
            {
              key: 'legal',
              title: t('company.legalName'),
              render: (_, d) => infoOf(d.id)?.legalName ?? '',
            },
            {
              key: 'isCompany',
              title: t('company.isCompany'),
              width: 100,
              render: (_, d) => {
                const on = flat.find((x) => x.id === d.id)?.isCompany === true
                const sw = (
                  <Switch
                    checked={on}
                    disabled={busy || d.status !== 'active'}
                    aria-label={`${d.name} ${t('company.isCompany')}`}
                    {...(on ? {} : { onChange: () => void save(d.id, true) })}
                  />
                )
                return on ? (
                  <Popconfirm title={t('company.unmarkConfirm')} onConfirm={() => void save(d.id, false)}>
                    {sw}
                  </Popconfirm>
                ) : (
                  sw
                )
              },
            },
            {
              key: 'actions',
              title: t('admin.actions'),
              render: (_, d) =>
                flat.find((x) => x.id === d.id)?.isCompany && (
                  <Button size="small" onClick={() => openInfo(d)}>
                    {t('company.edit')}
                  </Button>
                ),
            },
          ]}
        />
        <Modal
          open={editing !== undefined}
          title={`${t('company.edit')} · ${editing?.name ?? ''}`}
          onCancel={() => setEditing(undefined)}
          onOk={() => void submitInfo()}
          okText={t('common.save')}
          cancelText={t('common.cancel')}
          okButtonProps={{ loading: busy }}
          forceRender
        >
          <Form form={form} layout="vertical">
            <Form.Item name="legalName" label={t('company.legalName')} rules={[{ max: 200 }]}>
              <Input />
            </Form.Item>
            <Form.Item name="shortName" label={t('company.shortName')} rules={[{ max: 50 }]}>
              <Input />
            </Form.Item>
            <Form.Item name="taxId" label={t('company.taxId')} rules={[{ max: 50 }]}>
              <Input />
            </Form.Item>
            <Form.Item name="address" label={t('company.address')} rules={[{ max: 300 }]}>
              <Input />
            </Form.Item>
          </Form>
        </Modal>
      </Card>
    </AdminPage>
  )
}
