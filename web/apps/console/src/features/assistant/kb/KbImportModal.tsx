// 导入资料（第 22.2 节，ADR-355）：粘贴文本或上传 txt / md / docx / PDF（可多选，大文件分片上传）；
// 导入后 AI 自动整理进知识库。扫描版 PDF 等读不出文字的文件逐个给出原因。

import { InboxOutlined } from '@ant-design/icons'
import { useQueryClient } from '@tanstack/react-query'
import { importKbText, KB_LIST_KEY, kbAcceptFile, kbKey, uploadKbFile } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, tokens } from '@zeokeel/ui'
import { App, Form, Input, Modal, Progress, Tabs, Upload } from 'antd'
import { useState } from 'react'
import { idem } from '../../../shared/useAction.ts'

export function KbImportModal({ kbId, onClose }: { kbId: string; onClose: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const [tab, setTab] = useState<'upload' | 'paste'>('upload')
  const [title, setTitle] = useState('')
  const [text, setText] = useState('')
  const [files, setFiles] = useState<File[]>([])
  const [busy, setBusy] = useState(false)
  const [progress, setProgress] = useState<{ name: string; percent: number }>()
  const [errors, setErrors] = useState<string[]>([])
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: kbKey(kbId) })
    void qc.invalidateQueries({ queryKey: ['platform.kb.source.list', kbId] })
    void qc.invalidateQueries({ queryKey: ['platform.kb.compile.list', kbId] })
    void qc.invalidateQueries({ queryKey: KB_LIST_KEY })
  }
  const submit = async () => {
    setErrors([])
    if (tab === 'paste') {
      if (!title.trim() || !text.trim()) {
        setErrors([t(!title.trim() ? 'knowledgeBase.source.titlePlaceholder' : 'knowledgeBase.source.textPlaceholder')])
        return
      }
      setBusy(true)
      try {
        await importKbText(client, { kbId, title: title.trim(), text }, idem())
        void message.success(t('knowledgeBase.source.imported'))
        refresh()
        onClose()
      } catch (e) {
        setErrors([errorText(t, e)])
      } finally {
        setBusy(false)
      }
      return
    }
    if (files.length === 0) {
      setErrors([t('knowledgeBase.source.drop')])
      return
    }
    setBusy(true)
    const failed: string[] = []
    let ok = 0
    for (const f of files) {
      const bad = kbAcceptFile(f)
      if (bad) {
        failed.push(
          t(bad === 'format' ? 'knowledgeBase.source.badFormat' : 'knowledgeBase.source.tooLarge', { name: f.name }),
        )
        continue
      }
      try {
        setProgress({ name: f.name, percent: 0 })
        const r = await uploadKbFile(client, kbId, f, {
          onProgress: (p) => setProgress({ name: f.name, percent: Math.round(p * 100) }),
        })
        if (r.status === 'failed')
          failed.push(t('knowledgeBase.source.importedFailed', { name: f.name, reason: r.error ?? '' }))
        else ok++
      } catch (e) {
        failed.push(t('knowledgeBase.source.importedFailed', { name: f.name, reason: errorText(t, e) }))
      }
    }
    setProgress(undefined)
    setBusy(false)
    refresh()
    if (ok > 0) void message.success(t('knowledgeBase.source.imported'))
    if (failed.length > 0) {
      setErrors(failed)
      setFiles([])
    } else onClose()
  }
  return (
    <Modal
      open
      width={640}
      title={t('knowledgeBase.source.import')}
      okText={t('knowledgeBase.source.submit')}
      okButtonProps={{ loading: busy, 'data-action': 'kb-import-ok' } as never}
      onOk={() => void submit()}
      onCancel={() => !busy && onClose()}
      maskClosable={false}
      destroyOnHidden
    >
      <Tabs
        activeKey={tab}
        onChange={(k) => {
          setTab(k as 'upload' | 'paste')
          setErrors([])
        }}
        items={[
          {
            key: 'upload',
            label: t('knowledgeBase.source.upload'),
            children: (
              <div data-zk="kb-import-upload">
                <Upload.Dragger
                  multiple
                  accept=".txt,.md,.markdown,.docx,.pdf"
                  fileList={files.map((f, i) => ({ uid: `${i}-${f.name}`, name: f.name, status: 'done' as const }))}
                  beforeUpload={(f) => {
                    setFiles((prev) => [...prev, f])
                    return false
                  }}
                  onRemove={(file) => {
                    setFiles((prev) => prev.filter((f, i) => `${i}-${f.name}` !== file.uid))
                  }}
                  disabled={busy}
                >
                  <p className="ant-upload-drag-icon">
                    <InboxOutlined />
                  </p>
                  <p>{t('knowledgeBase.source.drop')}</p>
                  <p style={{ color: cssVar('color.textTertiary'), fontSize: tokens.font.size.xs }}>
                    {t('knowledgeBase.source.uploadHint')}
                  </p>
                </Upload.Dragger>
                {progress && (
                  <div style={{ marginTop: tokens.space[2] }}>
                    <div style={{ fontSize: tokens.font.size.xs }}>{t('knowledgeBase.source.uploading', progress)}</div>
                    <Progress percent={progress.percent} size="small" />
                  </div>
                )}
              </div>
            ),
          },
          {
            key: 'paste',
            label: t('knowledgeBase.source.paste'),
            children: (
              <div data-zk="kb-import-paste" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
                <Form.Item layout="vertical" label={t('knowledgeBase.source.titleLabel')} style={{ marginBottom: 0 }}>
                  <Input
                    data-zk="kb-import-title"
                    maxLength={200}
                    value={title}
                    placeholder={t('knowledgeBase.source.titlePlaceholder')}
                    onChange={(e) => setTitle(e.target.value)}
                  />
                </Form.Item>
                <Form.Item layout="vertical" label={t('knowledgeBase.source.text')} style={{ marginBottom: 0 }}>
                  <Input.TextArea
                    data-zk="kb-import-text"
                    value={text}
                    autoSize={{ minRows: 8, maxRows: 16 }}
                    placeholder={t('knowledgeBase.source.textPlaceholder')}
                    onChange={(e) => setText(e.target.value)}
                  />
                </Form.Item>
              </div>
            ),
          },
        ]}
      />
      {errors.length > 0 && (
        <ul
          role="alert"
          data-zk="kb-import-errors"
          style={{ color: cssVar('color.error'), margin: `${tokens.space[2]}px 0 0`, paddingLeft: tokens.space[5] }}
        >
          {errors.map((e) => (
            <li key={e}>{e}</li>
          ))}
        </ul>
      )}
    </Modal>
  )
}
