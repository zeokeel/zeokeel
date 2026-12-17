import { ImportOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ApiError, type AppItemV2 } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText } from '@zeokeel/ui'
import { Alert, App, Button, Checkbox, Modal, Space, Typography } from 'antd'
import { useState } from 'react'
import { idem } from '../../shared/useAction.ts'
import { BundlePicker, BundleSummary } from '../platform-admin/AppImportDialog.tsx'
import { type BundleCheck, upgradeImportInput } from '../platform-admin/appBundle.ts'
import { useCapabilities } from '../useNav.ts'
import { refreshAfterSave } from './api.ts'

/**
 * 构建工作室 · 发布与版本 "从导出包更新"（platform.app.import 升级导入，第 6.19.3 节，ADR-097 / ADR-122）：
 * 选择其他部署导出的本应用版本 → 预检 → 确认（high 风险，在确认对话框中由本人确认）→ 存为待发布的修改；
 * 之后本页的变更清单与迁移计划即为导入结果的预览，发布仍走正常流程。
 */
export function UpgradeImportButton({ app }: { app: string }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const caps = useCapabilities()
  const [open, setOpen] = useState(false)
  const [check, setCheck] = useState<{ c: BundleCheck; file: string } | null>(null)
  const [replace, setReplace] = useState(false)
  const [conflict, setConflict] = useState(false)
  const [busy, setBusy] = useState(false)
  const info = useQuery({
    queryKey: ['platform.app.get', app],
    enabled: open,
    queryFn: () => client.call<AppItemV2>('platform.app.get', { key: app }),
  })
  if (!caps?.has('platform.app.import')) return null
  const close = () => {
    setOpen(false)
    setCheck(null)
    setReplace(false)
    setConflict(false)
  }
  const submit = async () => {
    if (check?.c.kind !== 'v1') return
    setBusy(true)
    try {
      await client.call('platform.app.import', upgradeImportInput(app, check.c.content, replace), idem())
      await refreshAfterSave(qc, app)
      void message.success(t('appBundle.upgraded'))
      close()
    } catch (e) {
      if (e instanceof ApiError && e.code === 'conflict') setConflict(true)
      else void message.error(errorText(t, e))
    } finally {
      setBusy(false)
    }
  }
  const hasDraft = info.data?.hasDraft === true || conflict
  return (
    <>
      <Button icon={<ImportOutlined />} data-action="upgrade-import" onClick={() => setOpen(true)}>
        {t('appBundle.upgrade')}
      </Button>
      <Modal
        open={open}
        title={t('appBundle.upgradeTitle')}
        okText={t('appBundle.upgradeSubmit')}
        okButtonProps={{ disabled: check?.c.kind !== 'v1' }}
        confirmLoading={busy}
        onOk={() => void submit()}
        onCancel={close}
        destroyOnHidden
        width={640}
      >
        <Space orientation="vertical" style={{ width: '100%' }} size="middle">
          <Typography.Paragraph type="secondary" style={{ marginBottom: 0 }}>
            {t('appBundle.upgradeIntro')}
          </Typography.Paragraph>
          <BundlePicker onCheck={(c, file) => setCheck({ c, file })} />
          {check && (
            <>
              <Typography.Text type="secondary">{check.file}</Typography.Text>
              <BundleSummary check={check.c} />
              {check.c.kind === 'v1' && check.c.app.key !== app && (
                <Alert type="warning" showIcon title={t('appBundle.upgradeMismatch', { key: check.c.app.key, app })} />
              )}
            </>
          )}
          {conflict && <Alert type="error" showIcon title={t('appBundle.conflict')} />}
          {hasDraft && (
            <Checkbox checked={replace} onChange={(e) => setReplace(e.target.checked)} data-zk="replace-draft">
              {t('appBundle.replaceDraft')}
              <Typography.Text type="secondary" style={{ display: 'block' }}>
                {t('appBundle.replaceDraftHint')}
              </Typography.Text>
            </Checkbox>
          )}
        </Space>
      </Modal>
    </>
  )
}
