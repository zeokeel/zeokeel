// 保存的视图工具条（规格第 12.9 节）：个人视图列表、另存为、覆盖保存、默认视图、删除。
import { useTranslation } from '@zeokeel/i18n'
import { StatusTag, tokens } from '@zeokeel/ui'
import { Alert, App, Button, Checkbox, Dropdown, Form, Input, Modal, Select, Space } from 'antd'
import { useState } from 'react'
import { MAX_NAME_LENGTH, type SavedView, type SavedViewError } from './savedViews.ts'

export interface SavedViewBarProps {
  views: readonly SavedView[]
  /** 当前应用的保存的视图；省略表示 View 本身（或对象默认列表）。 */
  activeId?: string
  /** 当前表格状态与所选视图不同。 */
  dirty?: boolean
  /** 所选视图引用了已删除或不可读的字段（已忽略）。 */
  invalid?: boolean
  onSelect: (id: string | undefined) => void
  /** 另存为新视图。 */
  onSaveAs: (input: { name: string; isDefault: boolean }) => Promise<void>
  /** 用当前表格状态覆盖所选视图。 */
  onOverwrite?: () => Promise<void>
  onSetDefault: (id: string, isDefault: boolean) => Promise<void>
  onDelete: (id: string) => Promise<void>
  /** 提交前校验（validateSavedView）。 */
  validate: (name: string, id?: string) => SavedViewError | undefined
}

const NONE = ''

function SaveAsDialog({
  open,
  onClose,
  onSubmit,
  validate,
}: {
  open: boolean
  onClose: () => void
  onSubmit: (input: { name: string; isDefault: boolean }) => Promise<void>
  validate: (name: string) => SavedViewError | undefined
}) {
  const { t } = useTranslation()
  const [name, setName] = useState('')
  const [isDefault, setIsDefault] = useState(false)
  const [error, setError] = useState<SavedViewError>()
  const [busy, setBusy] = useState(false)
  const submit = async () => {
    const e = validate(name)
    setError(e)
    if (e) return
    setBusy(true)
    try {
      await onSubmit({ name: name.trim(), isDefault })
      setName('')
      setIsDefault(false)
      onClose()
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      open={open}
      title={t('savedView.saveAsTitle')}
      okText={t('savedView.save')}
      confirmLoading={busy}
      onOk={() => void submit()}
      onCancel={onClose}
      destroyOnHidden
    >
      <Form layout="vertical" onFinish={() => void submit()}>
        <Form.Item
          label={t('savedView.name')}
          required
          validateStatus={error ? 'error' : ''}
          help={error ? t(`savedView.errors.${error}`) : undefined}
        >
          <Input
            autoFocus
            value={name}
            maxLength={MAX_NAME_LENGTH}
            showCount
            onChange={(e) => setName(e.target.value)}
            onPressEnter={() => void submit()}
          />
        </Form.Item>
        <Checkbox checked={isDefault} onChange={(e) => setIsDefault(e.target.checked)}>
          {t('savedView.setDefault')}
        </Checkbox>
      </Form>
    </Modal>
  )
}

export function SavedViewBar(p: SavedViewBarProps) {
  const { t } = useTranslation()
  const { modal, message } = App.useApp()
  const [saveAs, setSaveAs] = useState(false)
  const active = p.views.find((v) => v.id === p.activeId)
  const run = async (f: () => Promise<void>, done: string) => {
    await f()
    void message.success(done)
  }
  const options = [
    { value: NONE, label: t('savedView.defaultList') },
    ...p.views.map((v) => ({
      value: v.id,
      label: (
        <span data-saved-view={v.id}>
          {v.name}
          {v.isDefault && (
            <StatusTag tone="processing" style={{ marginInlineStart: 8 }}>
              {t('savedView.isDefault')}
            </StatusTag>
          )}
        </span>
      ),
    })),
  ]
  // 放在列表工具栏的同一行（ADR-140）：本身不占整行；视图失效提示单独占一行
  return (
    <>
      <Space wrap data-zk="saved-views">
        <Select
          aria-label={t('savedView.label')}
          style={{ minWidth: tokens.control.width.sm }}
          value={active ? active.id : NONE}
          options={options}
          onChange={(v: string) => p.onSelect(v === NONE ? undefined : v)}
        />
        {active && p.dirty && p.onOverwrite && (
          <Button
            data-action="overwrite"
            onClick={() => void run(p.onOverwrite as () => Promise<void>, t('savedView.saved'))}
          >
            {t('savedView.save')}
          </Button>
        )}
        <Button data-action="save-as" onClick={() => setSaveAs(true)}>
          {t('savedView.saveAs')}
        </Button>
        {active && (
          <Dropdown
            trigger={['click']}
            menu={{
              items: [
                {
                  key: 'default',
                  label: active.isDefault ? t('savedView.unsetDefault') : t('savedView.setDefault'),
                },
                { key: 'delete', danger: true, label: t('savedView.delete') },
              ],
              onClick: ({ key }) => {
                if (key === 'default') {
                  void run(() => p.onSetDefault(active.id, !active.isDefault), t('savedView.saved'))
                } else {
                  modal.confirm({
                    title: t('savedView.deleteConfirm', { name: active.name }),
                    okButtonProps: { danger: true },
                    onOk: () => run(() => p.onDelete(active.id), t('savedView.deleted')),
                  })
                }
              },
            }}
          >
            <Button data-action="manage">{t('savedView.manage')}</Button>
          </Dropdown>
        )}
      </Space>
      {p.invalid && (
        <Alert type="warning" showIcon title={t('savedView.invalidSpec')} style={{ flexBasis: '100%', order: 99 }} />
      )}
      <SaveAsDialog
        open={saveAs}
        onClose={() => setSaveAs(false)}
        onSubmit={(i) => run(() => p.onSaveAs(i), t('savedView.saved'))}
        validate={(name) => p.validate(name)}
      />
    </>
  )
}
