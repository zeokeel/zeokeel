// 页面编辑（第 22.3 节，ADR-357）：知识库管理员新建或修改一页；Markdown 编辑与预览；
// 带编辑开始时的版本号保存，期间被 AI 或他人修改会提示冲突；可锁定页面让 AI 整理时不修改。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { getKbPage, kbKey, kbPageKey, saveKbPage } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, hairline, tokens } from '@zeokeel/ui'
import { Alert, App, Checkbox, Form, Grid, Input, Modal, Segmented, Skeleton } from 'antd'
import { useEffect, useState } from 'react'
import { idem } from '../../../shared/useAction.ts'
import { KbMarkdown } from './KbMarkdown.tsx'

export function KbPageEditor({
  kbId,
  path,
  onClose,
}: {
  kbId: string
  /** 编辑已有页面；省略为新建。 */
  path?: string | undefined
  /** 保存后传入页面路径；取消时为空。 */
  onClose: (savedPath?: string) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message, modal } = App.useApp()
  const screens = Grid.useBreakpoint()
  const editing = Boolean(path)
  const q = useQuery({
    queryKey: kbPageKey(kbId, path ?? ''),
    enabled: editing,
    queryFn: ({ signal }) => getKbPage(client, kbId, path ?? '', { signal }),
    staleTime: 0,
  })
  const [form, setForm] = useState({ path: '', title: '', summary: '', content: '', locked: false })
  const [base, setBase] = useState(0)
  const [dirty, setDirty] = useState(false)
  const [mode, setMode] = useState<'write' | 'preview'>('write')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState<string>()
  useEffect(() => {
    if (q.data && base === 0) {
      setForm({
        path: q.data.path,
        title: q.data.title,
        summary: q.data.summary,
        content: q.data.content,
        locked: q.data.locked,
      })
      setBase(q.data.version)
    }
  }, [q.data, base])
  const set = (patch: Partial<typeof form>) => {
    setForm((f) => ({ ...f, ...patch }))
    setDirty(true)
    setErr(undefined)
  }
  const cancel = () => {
    if (!dirty) return onClose()
    modal.confirm({
      title: t('knowledgeBase.page.discardTitle'),
      okText: t('knowledgeBase.page.discard'),
      okButtonProps: { danger: true },
      onOk: () => onClose(),
    })
  }
  const save = async () => {
    if (!form.path.trim()) return setErr(t('knowledgeBase.page.pathHint'))
    if (!form.content.trim()) return setErr(t('knowledgeBase.page.emptyContent'))
    setBusy(true)
    try {
      const orig = path ?? form.path.trim()
      const r = await saveKbPage(
        client,
        {
          kbId,
          path: orig,
          ...(editing && form.path.trim() !== path ? { newPath: form.path.trim() } : {}),
          title: form.title.trim(),
          summary: form.summary.trim(),
          content: form.content,
          locked: form.locked,
          ...(editing ? { baseVersion: base } : {}),
        },
        idem(),
      )
      void message.success(t('knowledgeBase.page.saved', { version: r.version }))
      qc.setQueryData(kbPageKey(kbId, r.path), r)
      void qc.invalidateQueries({ queryKey: kbKey(kbId) })
      onClose(r.path)
    } catch (e) {
      const code = (e as { code?: string })?.code
      setErr(code === 'conflict' ? t('knowledgeBase.page.conflict') : errorText(t, e))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      open
      width={screens.md ? 920 : '100%'}
      style={screens.md ? undefined : { top: 0, maxWidth: '100vw', margin: 0, paddingBottom: 0 }}
      title={editing ? t('knowledgeBase.page.edit') : t('knowledgeBase.page.new')}
      okText={t('knowledgeBase.page.save')}
      okButtonProps={{ loading: busy, 'data-action': 'kb-page-save' } as never}
      onOk={() => void save()}
      onCancel={cancel}
      maskClosable={false}
      destroyOnHidden
    >
      {editing && q.isPending ? (
        <Skeleton active />
      ) : (
        <div data-zk="kb-page-editor" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
          <Alert type="info" showIcon message={t('knowledgeBase.page.editTip')} />
          <div style={{ display: 'grid', gridTemplateColumns: screens.md ? '1fr 1fr' : '1fr', gap: tokens.space[3] }}>
            <Form.Item layout="vertical" label={t('knowledgeBase.page.path')} style={{ marginBottom: 0 }}>
              <Input
                data-zk="kb-editor-path"
                value={form.path}
                maxLength={200}
                disabled={path === 'index'}
                placeholder={t('knowledgeBase.page.pathHint')}
                onChange={(e) => set({ path: e.target.value })}
              />
            </Form.Item>
            <Form.Item layout="vertical" label={t('knowledgeBase.page.pageTitle')} style={{ marginBottom: 0 }}>
              <Input
                data-zk="kb-editor-title"
                value={form.title}
                maxLength={200}
                onChange={(e) => set({ title: e.target.value })}
              />
            </Form.Item>
          </div>
          <Form.Item layout="vertical" label={t('knowledgeBase.page.summary')} style={{ marginBottom: 0 }}>
            <Input
              value={form.summary}
              maxLength={300}
              placeholder={t('knowledgeBase.page.summaryHint')}
              onChange={(e) => set({ summary: e.target.value })}
            />
          </Form.Item>
          <div>
            <div
              style={{
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'space-between',
                marginBottom: tokens.space[1],
              }}
            >
              <span>{t('knowledgeBase.page.content')}</span>
              <Segmented
                size="small"
                value={mode}
                onChange={(v) => setMode(v as 'write' | 'preview')}
                options={[
                  { value: 'write', label: t('knowledgeBase.page.write') },
                  { value: 'preview', label: t('knowledgeBase.page.preview') },
                ]}
              />
            </div>
            {mode === 'write' ? (
              <Input.TextArea
                data-zk="kb-editor-content"
                value={form.content}
                autoSize={{ minRows: 12, maxRows: 24 }}
                style={{ fontFamily: tokens.font.familyMono }}
                onChange={(e) => set({ content: e.target.value })}
              />
            ) : (
              <div
                style={{
                  minHeight: 240,
                  padding: tokens.space[3],
                  border: hairline(cssVar('color.border')),
                  borderRadius: tokens.radius.control,
                }}
              >
                <KbMarkdown text={form.content} kbId={kbId} />
              </div>
            )}
          </div>
          <Checkbox checked={form.locked} onChange={(e) => set({ locked: e.target.checked })} data-zk="kb-editor-lock">
            {t('knowledgeBase.page.lock')}
          </Checkbox>
          {err && (
            <div role="alert" data-zk="kb-editor-error" style={{ color: cssVar('color.error') }}>
              {err}
            </div>
          )}
        </div>
      )}
    </Modal>
  )
}
