import { InboxOutlined } from '@ant-design/icons'
import { useQuery } from '@tanstack/react-query'
import type { AppJobOutput, JobListOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useMe } from '@zeokeel/renderer'
import { formatFileSize } from '@zeokeel/ui'
import { Alert, Descriptions, Form, Input, Modal, Radio, Select, Space, Typography, Upload } from 'antd'
import { useState } from 'react'
import { useApps } from '../../shared/apps.ts'
import { useDateTime } from '../../shared/datetime.ts'
import { idem, useAction } from '../../shared/useAction.ts'
import { validAppKey } from './AppsPage.tsx'
import { appImportInput, type BundleCheck, type ExportChoice, exportFileChoices, readBundle } from './appBundle.ts'

/** 预检结果：来源应用、版本、导出时间与定义数量（第 15.2 节 v1 导出包）。 */
export function BundleSummary({ check }: { check: BundleCheck }) {
  const { t } = useTranslation()
  const dt = useDateTime()
  if (check.kind === 'data') return <Alert type="warning" showIcon title={t('appBundle.dataBundle')} />
  if (check.kind === 'invalid') return <Alert type="error" showIcon title={t(`appBundle.${check.reason}`)} />
  return (
    <Descriptions
      size="small"
      column={1}
      bordered
      title={t('appBundle.check')}
      data-zk="bundle-summary"
      items={[
        { key: 'app', label: t('appBundle.fromApp'), children: `${check.app.name}（${check.app.key}）` },
        ...(check.versionNo !== undefined
          ? [{ key: 'v', label: t('appBundle.version'), children: `v${check.versionNo}` }]
          : []),
        ...(check.exportedAt ? [{ key: 'at', label: t('appBundle.exportedAt'), children: dt(check.exportedAt) }] : []),
        {
          key: 'n',
          label: t('appBundle.resources'),
          children: t('appBundle.resourcesCount', { count: check.resources }),
        },
      ]}
    />
  )
}

/** 选择导出包文件并预检（不上传到服务器；v1 文本随导入请求提交）。 */
export function BundlePicker({ onCheck }: { onCheck: (c: BundleCheck, fileName: string) => void }) {
  const { t } = useTranslation()
  return (
    <Upload.Dragger
      accept=".json,.zst,application/json"
      multiple={false}
      showUploadList={false}
      beforeUpload={(file) => {
        void file.arrayBuffer().then((b) => onCheck(readBundle(new Uint8Array(b)), file.name))
        return false
      }}
    >
      <p className="ant-upload-drag-icon">
        <InboxOutlined />
      </p>
      <p className="ant-upload-text">{t('appBundle.pick')}</p>
      <p className="ant-upload-hint">{t('appBundle.pickHint')}</p>
    </Upload.Dragger>
  )
}

interface ImportForm {
  key: string
  name: string
}

/**
 * 平台管理 · 应用 "导入应用"（platform.app.import 新建导入，第 15.2 节，ADR-122）：
 * 上传只含定义的导出包（content）或从本人的导出记录中选择（fileId，含数据与附件）→ 预检 → 填写新应用标识与名称 →
 * 导入（high 风险，后端返回 428 后在确认对话框中由本人确认）。
 */
export function AppImportDialog({
  open,
  onClose,
  onStarted,
}: {
  open: boolean
  onClose: () => void
  onStarted: (jobId: string) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const dt = useDateTime()
  const me = useMe()
  const apps = useApps()
  const { busy, run } = useAction()
  const [form] = Form.useForm<ImportForm>()
  const [source, setSource] = useState<'upload' | 'mine'>('upload')
  const [check, setCheck] = useState<{ c: BundleCheck; file: string } | null>(null)
  const [choice, setChoice] = useState<ExportChoice | null>(null)
  const myId = me.data?.id
  const exports = useQuery({
    queryKey: ['platform.job.list', 'app.export', myId],
    enabled: open && source === 'mine' && !!myId,
    queryFn: async () =>
      exportFileChoices(
        (
          await client.call<JobListOutput>('platform.job.list', {
            kind: 'app.export',
            status: 'succeeded',
            createdBy: myId,
            limit: 50,
          })
        ).items,
      ),
  })
  const taken = new Set((apps.data ?? []).map((a) => a.key))
  const nameOf = (key: string) => (apps.data ?? []).find((a) => a.key === key)?.name ?? key
  const ready = source === 'upload' ? check?.c.kind === 'v1' : choice !== null
  const prefill = (key: string, name: string) => {
    // 同一部署中原应用标识已被占用：留空让用户填写新的
    form.setFieldsValue({ key: taken.has(key) ? '' : key, name })
  }
  const reset = () => {
    setCheck(null)
    setChoice(null)
    form.resetFields()
  }
  const submit = async () => {
    const v = await form.validateFields()
    const src =
      source === 'upload'
        ? check?.c.kind === 'v1'
          ? { content: check.c.content }
          : undefined
        : choice?.fileId
          ? { fileId: choice.fileId }
          : choice?.content
            ? { content: choice.content }
            : undefined
    if (!src) return
    await run(async () => {
      const out = await client.call<AppJobOutput>('platform.app.import', { ...appImportInput(v, src) }, idem())
      onStarted(out.jobId)
      reset()
      onClose()
    })
  }
  return (
    <Modal
      open={open}
      title={t('appBundle.importTitle')}
      okText={t('appBundle.submit')}
      okButtonProps={{ disabled: !ready, ...({ 'data-action': 'submit-import' } as Record<`data-${string}`, string>) }}
      confirmLoading={busy}
      onOk={() => void submit()}
      onCancel={() => {
        reset()
        onClose()
      }}
      destroyOnHidden
      width={640}
    >
      <Space orientation="vertical" style={{ width: '100%' }} size="middle">
        <Typography.Paragraph type="secondary" style={{ marginBottom: 0 }}>
          {t('appBundle.importIntro')}
        </Typography.Paragraph>
        <Radio.Group
          value={source}
          optionType="button"
          onChange={(e) => {
            setSource(e.target.value as 'upload' | 'mine')
            reset()
          }}
          options={[
            { value: 'upload', label: t('appBundle.sourceUpload') },
            { value: 'mine', label: t('appBundle.sourceMine') },
          ]}
        />
        {source === 'upload' ? (
          <>
            <BundlePicker
              onCheck={(c, file) => {
                setCheck({ c, file })
                if (c.kind === 'v1') prefill(c.app.key, c.app.name)
              }}
            />
            {check && (
              <>
                <Typography.Text type="secondary">{check.file}</Typography.Text>
                <BundleSummary check={check.c} />
              </>
            )}
          </>
        ) : exports.data && exports.data.length === 0 ? (
          <Alert type="info" showIcon title={t('appBundle.noExports')} />
        ) : (
          <Select
            style={{ width: '100%' }}
            loading={exports.isPending}
            aria-label={t('appBundle.sourceMine')}
            data-zk="export-choice"
            value={choice?.jobId}
            onChange={(id: string) => {
              const c = exports.data?.find((x) => x.jobId === id) ?? null
              setChoice(c)
              if (c) prefill(c.app, nameOf(c.app))
            }}
            options={(exports.data ?? []).map((c) => ({
              value: c.jobId,
              label: `${t('appBundle.exportChoice', {
                app: nameOf(c.app),
                version: c.versionNo,
                size: formatFileSize(c.bytes, { style: 'fixed' }),
                time: dt(c.createdAt),
              })} · ${t(c.fileId ? 'appBundle.withData' : 'appBundle.definitionOnly')}`,
            }))}
          />
        )}
        {ready && (
          <Form form={form} layout="vertical" preserve={false}>
            <Form.Item
              name="key"
              label={t('appBundle.newKey')}
              extra={t('appsAdmin.keyHint')}
              rules={[
                {
                  validator: (_r, v?: string) => {
                    const key = (v ?? '').trim()
                    if (!validAppKey(key)) return Promise.reject(new Error(t('appsAdmin.keyInvalid')))
                    if (taken.has(key)) return Promise.reject(new Error(t('appBundle.keyTaken', { key })))
                    return Promise.resolve()
                  },
                },
              ]}
            >
              <Input />
            </Form.Item>
            <Form.Item name="name" label={t('appBundle.newName')} rules={[{ required: true, max: 100 }]}>
              <Input />
            </Form.Item>
          </Form>
        )}
      </Space>
    </Modal>
  )
}
