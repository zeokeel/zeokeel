import { useQueryClient } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import {
  type SavedView,
  type SavedViewError,
  savedViewActions,
  savedViewsFor,
  useApiClient,
  useManifest,
  validateSavedView,
} from '@zeokeel/renderer'
import { EmptyState, ErrorState, errorText, StatusTag } from '@zeokeel/ui'
import { Alert, App, Button, Card, Form, Input, Modal, Select, Skeleton, Space, Table, Typography } from 'antd'
import { useState } from 'react'
import { Link } from 'react-router'
import { useApps } from '../../shared/apps.ts'
import { type SavedViewRow, savedViewRows } from './rows.ts'

export interface SavedViewTableProps {
  rows: SavedViewRow[]
  onRename: (view: SavedView, name: string) => Promise<void>
  onSetDefault: (view: SavedView, isDefault: boolean) => Promise<void>
  onDelete: (view: SavedView) => Promise<void>
  validate: (view: SavedView, name: string) => SavedViewError | undefined
}

function RenameDialog({
  view,
  onClose,
  onSubmit,
  validate,
}: {
  view: SavedView | undefined
  onClose: () => void
  onSubmit: (view: SavedView, name: string) => Promise<void>
  validate: (view: SavedView, name: string) => SavedViewError | undefined
}) {
  const { t } = useTranslation()
  const [name, setName] = useState('')
  const [error, setError] = useState<SavedViewError>()
  const [busy, setBusy] = useState(false)
  const submit = async () => {
    if (!view) return
    const e = validate(view, name)
    setError(e)
    if (e) return
    setBusy(true)
    try {
      await onSubmit(view, name.trim())
      onClose()
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      okText={t('common.save')}
      open={view !== undefined}
      title={t('savedViews.rename')}
      confirmLoading={busy}
      onOk={() => void submit()}
      onCancel={onClose}
      afterOpenChange={(open) => {
        if (open && view) {
          setName(view.name)
          setError(undefined)
        }
      }}
      destroyOnHidden
    >
      <Form layout="vertical" onFinish={() => void submit()}>
        <Form.Item
          label={t('savedViews.name')}
          required
          validateStatus={error ? 'error' : ''}
          help={error ? t(`savedView.errors.${error}`) : undefined}
        >
          <Input autoFocus value={name} maxLength={64} showCount onChange={(e) => setName(e.target.value)} />
        </Form.Item>
      </Form>
    </Modal>
  )
}

export function SavedViewTable({ rows, onRename, onSetDefault, onDelete, validate }: SavedViewTableProps) {
  const { t } = useTranslation()
  const { modal, message } = App.useApp()
  const [renaming, setRenaming] = useState<SavedView>()
  const done = async (f: () => Promise<void>, text: string) => {
    try {
      await f()
      void message.success(text)
    } catch (e) {
      void message.error(errorText(t, e))
    }
  }
  if (rows.length === 0) return <EmptyState illustration="list" title={t('savedViews.none')} />
  return (
    <>
      <Table<SavedViewRow>
        rowKey={(r) => r.view.id}
        pagination={false}
        dataSource={rows}
        columns={[
          {
            key: 'name',
            title: t('savedViews.name'),
            render: (_, r) => (
              <Space>
                <Link to={r.link}>{r.view.name}</Link>
                {r.view.isDefault && <StatusTag tone="processing">{t('savedViews.isDefault')}</StatusTag>}
              </Space>
            ),
          },
          { key: 'object', title: t('savedViews.object'), render: (_, r) => r.objectTitle },
          {
            key: 'base',
            title: t('savedViews.baseView'),
            render: (_, r) =>
              r.baseViewTitle ?? <Typography.Text type="secondary">{t('savedViews.objectList')}</Typography.Text>,
          },
          {
            key: 'actions',
            title: t('savedViews.actions'),
            render: (_, r) => (
              <Space size="small" wrap>
                <Button size="small" data-action="rename" onClick={() => setRenaming(r.view)}>
                  {t('savedViews.rename')}
                </Button>
                <Button
                  size="small"
                  data-action="default"
                  onClick={() => void done(() => onSetDefault(r.view, !r.view.isDefault), t('savedViews.saved'))}
                >
                  {r.view.isDefault ? t('savedViews.unsetDefault') : t('savedViews.setDefault')}
                </Button>
                <Button
                  size="small"
                  danger
                  data-action="delete"
                  onClick={() =>
                    modal.confirm({
                      title: t('savedViews.deleteConfirm', { name: r.view.name }),
                      okText: t('savedViews.delete'),
                      okButtonProps: { danger: true },
                      onOk: () => done(() => onDelete(r.view), t('savedViews.deleted')),
                    })
                  }
                >
                  {t('savedViews.delete')}
                </Button>
              </Space>
            ),
          },
        ]}
      />
      <RenameDialog
        view={renaming}
        onClose={() => setRenaming(undefined)}
        onSubmit={(v, name) => done(() => onRename(v, name), t('savedViews.saved'))}
        validate={validate}
      />
    </>
  )
}

function AppSavedViews({ app }: { app: string }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const manifest = useManifest(app)
  if (manifest.error) return <Alert type="error" showIcon title={errorText(t, manifest.error)} />
  if (!manifest.data) return <Skeleton active />
  const m = manifest.data
  const actions = (v: SavedView) =>
    savedViewActions({
      client,
      app,
      object: v.object,
      ...(v.baseView ? { baseView: v.baseView } : {}),
      invalidate: () => qc.invalidateQueries({ queryKey: ['manifest', app] }),
    })
  return (
    <SavedViewTable
      rows={savedViewRows(app, m)}
      onRename={(v, name) => actions(v).rename(v, name)}
      onSetDefault={(v, d) => actions(v).setDefault(v, d)}
      onDelete={(v) => actions(v).remove(v.id)}
      validate={(v, name) =>
        validateSavedView(
          { id: v.id, name, spec: v.spec },
          savedViewsFor(m.savedViews, v.object, v.baseView ?? undefined),
        )
      }
    />
  )
}

export function SavedViewsPage() {
  const { t } = useTranslation()
  const apps = useApps()
  const [app, setApp] = useState<string>()
  const selected = app ?? apps.data?.[0]?.key
  return (
    <Card title={t('savedViews.title')}>
      <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
        <Typography.Paragraph type="secondary" style={{ margin: 0 }}>
          {t('savedViews.intro')}
        </Typography.Paragraph>
        {/* 出错且没有已加载的数据时只显示错误与重试，不显示空状态（ADR-130） */}
        {apps.error && apps.data === undefined ? (
          <ErrorState error={apps.error} onRetry={() => void apps.refetch()} />
        ) : (
          <Select
            aria-label={t('savedViews.app')}
            placeholder={t('savedViews.selectApp')}
            style={{ minWidth: 240 }}
            loading={apps.isPending}
            value={selected}
            onChange={setApp}
            options={(apps.data ?? []).map((a) => ({ value: a.key, label: a.name }))}
          />
        )}
        {selected && <AppSavedViews key={selected} app={selected} />}
      </Space>
    </Card>
  )
}
