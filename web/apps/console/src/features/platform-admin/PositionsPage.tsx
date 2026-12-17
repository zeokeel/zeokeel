import { useQuery, useQueryClient } from '@tanstack/react-query'
import type { Position, PositionListOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, ErrorState, RowActions, StatusTag } from '@zeokeel/ui'
import { Button, Card, Form, Input, InputNumber, Modal, Space, Switch, Table, Tag } from 'antd'
import { type ReactNode, useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import { AdminPage } from './AdminPage.tsx'
import { type PositionForm, positionInput, positionPatch } from './org.ts'

export const POSITIONS_KEY = 'platform.position.list'

/** 岗位列表（platform.position.list，含已归档）。 */
export function usePositions(includeArchived = false) {
  const client = useApiClient()
  return useQuery({
    queryKey: [POSITIONS_KEY, includeArchived],
    queryFn: ({ signal }) => client.call<PositionListOutput>(POSITIONS_KEY, { includeArchived }, { signal }),
  })
}

/** 岗位表格：名称、编码、职级、在任人数、状态；已归档的不能再编辑或归档。 */
export function PositionsTable({
  rows,
  loading,
  busy,
  onEdit,
  onArchive,
  empty,
}: {
  rows: Position[]
  loading?: boolean
  busy?: boolean
  onEdit: (p: Position) => void
  onArchive: (p: Position) => void
  empty?: ReactNode
}) {
  const { t } = useTranslation()
  return (
    <Table<Position>
      rowKey="id"
      size="middle"
      loading={loading}
      dataSource={[...rows].sort((a, b) => b.level - a.level || a.name.localeCompare(b.name))}
      pagination={false}
      locale={{
        emptyText: empty ?? (
          <EmptyState size="compact" title={t('positions.empty')} description={t('positions.emptyHint')} />
        ),
      }}
      columns={[
        {
          key: 'name',
          title: t('positions.name'),
          render: (_, p) => (
            <Space>
              {p.name}
              {p.status === 'archived' && <Tag>{t('positions.statusName.archived')}</Tag>}
            </Space>
          ),
        },
        { key: 'code', title: t('positions.code'), render: (_, p) => <code>{p.code}</code> },
        {
          key: 'level',
          title: t('positions.level'),
          width: 100,
          render: (_, p) => <StatusTag tone="neutral">{t('positions.levelValue', { level: p.level })}</StatusTag>,
        },
        { key: 'holders', title: t('positions.holders'), width: 100, render: (_, p) => p.holderCount ?? 0 },
        {
          key: 'actions',
          title: t('admin.actions'),
          render: (_, p) =>
            p.status !== 'archived' && (
              <RowActions
                actions={[
                  { key: 'edit', label: t('admin.edit'), action: 'edit-position', onClick: () => onEdit(p) },
                  {
                    key: 'archive',
                    label: t('positions.archive'),
                    action: 'archive-position',
                    danger: true,
                    disabled: busy,
                    confirm: { title: t('positions.archiveConfirm') },
                    onClick: () => onArchive(p),
                  },
                ]}
              />
            ),
        },
      ]}
    />
  )
}

/** /admin/positions：岗位与职级（platform.position.list / create / update / archive）。 */
export function PositionsPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const [showArchived, setShowArchived] = useState(false)
  const [dialog, setDialog] = useState<{ mode: 'create' } | { mode: 'edit'; position: Position }>()
  const [form] = Form.useForm<PositionForm>()
  const q = usePositions(showArchived)

  const open = (d: NonNullable<typeof dialog>) => {
    setDialog(d)
    form.resetFields()
    form.setFieldsValue(
      d.mode === 'edit'
        ? { code: d.position.code, name: d.position.name, level: d.position.level }
        : { code: '', name: '', level: 1 },
    )
  }
  const done = async () => {
    void message.success(t('admin.saved'))
    setDialog(undefined)
    await qc.invalidateQueries({ queryKey: [POSITIONS_KEY] })
  }
  const submit = async () => {
    const v = await form.validateFields()
    if (!dialog) return
    void run(async () => {
      if (dialog.mode === 'create') await client.call('platform.position.create', { ...positionInput(v) }, idem())
      else await client.call('platform.position.update', { ...positionPatch(dialog.position, v) }, idem())
      await done()
    })
  }
  const archive = (p: Position) =>
    void run(async () => {
      await client.call('platform.position.archive', { id: p.id }, idem())
      await done()
    })

  return (
    <AdminPage
      title={t('positions.title')}
      description={t('positions.subtitle')}
      actions={
        <Space>
          <Switch checked={showArchived} onChange={setShowArchived} aria-label={t('positions.showArchived')} />
          {t('positions.showArchived')}
          <Button type="primary" onClick={() => open({ mode: 'create' })}>
            {t('positions.create')}
          </Button>
        </Space>
      }
    >
      <Card>
        {/* 出错且没有已加载的数据时只显示错误与重试，不显示空状态（ADR-130） */}
        {q.error && q.data === undefined ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : (
          <PositionsTable
            rows={q.data?.items ?? []}
            loading={q.isPending}
            busy={busy}
            onEdit={(p) => open({ mode: 'edit', position: p })}
            onArchive={archive}
            empty={
              <EmptyState
                size="compact"
                title={t('positions.empty')}
                description={t('positions.emptyHint')}
                action={
                  <Button type="primary" onClick={() => open({ mode: 'create' })}>
                    {t('positions.create')}
                  </Button>
                }
              />
            }
          />
        )}
      </Card>
      <Modal
        open={dialog !== undefined}
        title={dialog?.mode === 'edit' ? t('positions.edit') : t('positions.create')}
        onCancel={() => setDialog(undefined)}
        onOk={() => void submit()}
        okText={t('common.save')}
        cancelText={t('common.cancel')}
        okButtonProps={{ loading: busy }}
        forceRender
      >
        <Form form={form} layout="vertical">
          <Form.Item name="name" label={t('positions.name')} rules={[{ required: true, whitespace: true, max: 100 }]}>
            <Input />
          </Form.Item>
          <Form.Item
            name="code"
            label={t('positions.code')}
            extra={t('positions.codeHint')}
            rules={[
              { required: true, whitespace: true, max: 64 },
              { pattern: /^\s*[A-Za-z0-9_-]+\s*$/, message: t('positions.codeInvalid') },
            ]}
          >
            <Input />
          </Form.Item>
          <Form.Item
            name="level"
            label={t('positions.level')}
            extra={t('positions.levelHint')}
            rules={[{ required: true }]}
          >
            <InputNumber min={0} max={99} precision={0} />
          </Form.Item>
        </Form>
      </Modal>
    </AdminPage>
  )
}
