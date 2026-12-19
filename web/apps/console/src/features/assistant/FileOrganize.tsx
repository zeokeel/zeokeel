import {
  type AssistantFileItem,
  mkdirAssistantFolder,
  moveAssistantFile,
  renameAssistantFile,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ConfirmButton, cssVar, errorText, Toolbar, tokens } from '@zeokeel/ui'
import { App, AutoComplete, Form, Input, Modal, Progress } from 'antd'
import { useState } from 'react'
import { idem } from '../../shared/useAction.ts'
import { formatBytes } from './workbench.ts'

// "我的文件" 的新建文件夹、重命名、移动（第 21.11.1 节，ADR-477）与大文件上传进度。

export type EntryNameError = 'required' | 'slash' | 'dot' | 'tooLong' | 'invalid'

/** 文件 / 文件夹名称校验，与后端 validateUploadName 同一规则。 */
export function entryNameError(name: string): EntryNameError | undefined {
  if (name.trim() === '') return 'required'
  if ([...name].length > 200) return 'tooLong'
  if (name.includes('/') || name.includes('\\')) return 'slash'
  if (name.startsWith('.')) return 'dot'
  // biome-ignore lint/suspicious/noControlCharactersInRegex: 与后端一致，拒绝控制字符
  if (/[\u0000-\u001f\u007f-\u009f]/.test(name)) return 'invalid'
  return undefined
}

function parentOf(path: string): string {
  const i = path.lastIndexOf('/')
  return i < 0 ? '' : path.slice(0, i)
}

/** 可以移动到的文件夹（'' 为工作区根）：去掉所在文件夹；移动文件夹时再去掉它自己与它下面的文件夹。 */
export function moveTargets(folders: string[], entry: { path: string; kind?: 'file' | 'dir' }): string[] {
  const parent = parentOf(entry.path)
  return ['', ...folders].filter((d) => {
    if (d === parent) return false
    if (entry.kind === 'dir' && (d === entry.path || d.startsWith(`${entry.path}/`))) return false
    return true
  })
}

export interface UploadProgress {
  name: string
  sent: number
  total: number
}

/** 大文件上传进度（分片上传，中断后自动续传）：文件名、已传 / 总大小、取消。 */
export function UploadProgressBar({ progress, onCancel }: { progress: UploadProgress; onCancel: () => void }) {
  const { t } = useTranslation()
  const pct = progress.total > 0 ? Math.floor((progress.sent / progress.total) * 100) : 0
  return (
    <div data-zk="files-upload-progress">
      <Toolbar
        actions={
          <ConfirmButton
            size="small"
            danger
            data-action="files-upload-cancel"
            confirm={{
              title: t('assistantFileOrganize.uploadCancelConfirm', { name: progress.name }),
              description: t('assistantFileOrganize.uploadCancelDesc'),
            }}
            onConfirm={onCancel}
          >
            {t('assistantFileOrganize.uploadCancel')}
          </ConfirmButton>
        }
      >
        <div style={{ display: 'flex', flexDirection: 'column', minWidth: 240, gap: tokens.space[1] }}>
          <span style={{ color: cssVar('color.textSecondary'), overflowWrap: 'anywhere' }}>
            {t('assistantFileOrganize.uploadProgress', {
              name: progress.name,
              sent: formatBytes(progress.sent),
              total: formatBytes(progress.total),
            })}
          </span>
          <Progress percent={pct} size="small" status="active" />
        </div>
      </Toolbar>
    </div>
  )
}

type Dialog =
  | { mode: 'mkdir' }
  | { mode: 'rename'; target: AssistantFileItem }
  | { mode: 'move'; target: AssistantFileItem }

/** 新建文件夹 / 重命名 / 移动的对话框；folders 是已知文件夹（移动时的候选）。 */
export function useFileOrganize({ folders, onDone }: { folders: string[]; onDone: (createdFolder?: string) => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const [dialog, setDialog] = useState<Dialog | undefined>()
  const [value, setValue] = useState('')
  const [busy, setBusy] = useState(false)
  const [key, setKey] = useState('')

  const open = (d: Dialog) => {
    setDialog(d)
    setKey(idem().idempotencyKey ?? '')
    setValue(d.mode === 'rename' ? d.target.name : '')
  }
  const nameErr = (): string | undefined => {
    if (!dialog || dialog.mode === 'move') return undefined
    const segs = dialog.mode === 'mkdir' ? value.split('/') : [value]
    for (const s of segs) {
      const e = entryNameError(s)
      if (e) return t(`assistantFileOrganize.nameError.${e}`)
    }
    return undefined
  }
  const err = value === '' && dialog?.mode !== 'move' ? undefined : nameErr()

  const submit = async () => {
    if (!dialog || nameErr()) return
    setBusy(true)
    const opts = key ? { idempotencyKey: key } : {}
    try {
      if (dialog.mode === 'mkdir') {
        const out = await mkdirAssistantFolder(client, value, opts)
        void message.success(
          t(out.created ? 'assistantFileOrganize.mkdirDone' : 'assistantFileOrganize.mkdirExists', { path: out.path }),
        )
        onDone(out.path)
      } else if (dialog.mode === 'rename') {
        const out = await renameAssistantFile(client, dialog.target.path, value, opts)
        void message.success(t('assistantFileOrganize.renameDone', { name: out.path.split('/').pop() ?? out.path }))
        onDone()
      } else {
        const dir = value.trim().replace(/^\/+|\/+$/g, '')
        await moveAssistantFile(client, dialog.target.path, dir, opts)
        void message.success(
          t('assistantFileOrganize.moveDone', { dir: dir === '' ? t('assistantFileOrganize.moveRoot') : dir }),
        )
        onDone()
      }
      setDialog(undefined)
    } catch (e) {
      void message.error(errorText(t, e))
    } finally {
      setBusy(false)
    }
  }

  const title =
    dialog?.mode === 'mkdir'
      ? t('assistantFileOrganize.mkdirTitle')
      : dialog?.mode === 'rename'
        ? t('assistantFileOrganize.renameTitle', { name: dialog.target.name })
        : dialog?.mode === 'move'
          ? t('assistantFileOrganize.moveTitle', { name: dialog.target.name })
          : ''
  const okText =
    dialog?.mode === 'mkdir'
      ? t('assistantFileOrganize.mkdir')
      : dialog?.mode === 'rename'
        ? t('assistantFileOrganize.rename')
        : t('assistantFileOrganize.move').replace('…', '')

  const modal = (
    <Modal
      open={dialog !== undefined}
      title={title}
      okText={okText}
      okButtonProps={{ disabled: !!nameErr(), ...({ 'data-action': 'files-organize-ok' } as object) }}
      confirmLoading={busy}
      onOk={() => void submit()}
      onCancel={() => setDialog(undefined)}
      destroyOnHidden
    >
      <Form layout="vertical" onFinish={() => void submit()}>
        {dialog?.mode === 'move' ? (
          <Form.Item label={t('assistantFileOrganize.moveLabel')}>
            <AutoComplete
              data-zk="files-move-dir"
              value={value}
              onChange={(v: string) => setValue(v)}
              placeholder={t('assistantFileOrganize.movePlaceholder')}
              options={moveTargets(folders, dialog.target).map((d) => ({
                value: d,
                label: d === '' ? t('assistantFileOrganize.moveRoot') : `${d}/`,
              }))}
              filterOption={(input, opt) => String(opt?.value ?? '').includes(input)}
            />
          </Form.Item>
        ) : (
          <Form.Item
            label={t(
              dialog?.mode === 'mkdir' ? 'assistantFileOrganize.mkdirLabel' : 'assistantFileOrganize.renameLabel',
            )}
            extra={dialog?.mode === 'mkdir' ? t('assistantFileOrganize.mkdirHint') : undefined}
            validateStatus={err ? 'error' : undefined}
            help={err}
          >
            <Input
              autoFocus
              data-zk={dialog?.mode === 'mkdir' ? 'files-mkdir-name' : 'files-rename-name'}
              value={value}
              maxLength={dialog?.mode === 'mkdir' ? 1024 : 200}
              onChange={(e) => setValue(e.target.value)}
              onPressEnter={() => void submit()}
            />
          </Form.Item>
        )}
      </Form>
    </Modal>
  )
  return {
    openMkdir: () => open({ mode: 'mkdir' }),
    openRename: (f: AssistantFileItem) => open({ mode: 'rename', target: f }),
    openMove: (f: AssistantFileItem) => open({ mode: 'move', target: f }),
    modal,
  }
}
