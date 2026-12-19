// 手机端 "我的文件" 的新建文件夹、重命名、移动（第 21.11.1 节；ADR-477 的能力，ADR-481 补移动端入口）。
import {
  type ApiClient,
  mkdirAssistantFolder,
  moveAssistantFile,
  renameAssistantFile,
  workspaceFolders,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, tokens } from '@zeokeel/ui'
import { Button, Input, List, Popup, Toast } from 'antd-mobile'
import { useEffect, useState } from 'react'
import { idem } from '../client.ts'

type Caller = Pick<ApiClient, 'call'>

export type OrganizeOp =
  | { mode: 'mkdir' }
  | { mode: 'rename'; target: { path: string; name: string } }
  | { mode: 'move'; target: { path: string; name: string } }

export type OrganizeNameError = 'required' | 'slash' | 'dot' | 'tooLong' | 'invalid'

function nameError(name: string): OrganizeNameError | undefined {
  if (name.trim() === '') return 'required'
  if ([...name].length > 200) return 'tooLong'
  if (name.includes('/') || name.includes('\\')) return 'slash'
  if (name.startsWith('.')) return 'dot'
  // biome-ignore lint/suspicious/noControlCharactersInRegex: 与后端 validateUploadName 一致，拒绝控制字符
  if (/[\u0000-\u001f\u007f-\u009f]/.test(name)) return 'invalid'
  return undefined
}

/** 名称校验（与后端 validateUploadName 同一规则）：新建文件夹可以用 / 分级，每一级分别校验。 */
export function organizeNameError(mode: 'mkdir' | 'rename', value: string): OrganizeNameError | undefined {
  for (const seg of mode === 'mkdir' ? value.split('/') : [value]) {
    const e = nameError(seg)
    if (e) return e
  }
  return undefined
}

const parentOf = (path: string) => (path.includes('/') ? path.slice(0, path.lastIndexOf('/')) : '')

/** 移动目标：工作区根（""）与已有文件夹（含本次新建的），去掉文件当前所在的文件夹。 */
export function moveTargets(paths: readonly string[], from: string, created: readonly string[] = []): string[] {
  const all = workspaceFolders([...paths, ...created.map((d) => `${d}/x`)])
  const here = parentOf(from)
  return ['', ...all].filter((d) => d !== here)
}

/** 提交一次整理操作，返回提示文案的参数。 */
export async function submitOrganize(client: Caller, op: OrganizeOp, value: string, key: string) {
  const opts = key ? { idempotencyKey: key } : {}
  if (op.mode === 'mkdir') return mkdirAssistantFolder(client, value, opts)
  if (op.mode === 'rename') return renameAssistantFile(client, op.target.path, value, opts)
  return moveAssistantFile(client, op.target.path, value, opts)
}

export interface MobileOrganizeBodyProps {
  op: OrganizeOp
  paths: readonly string[]
  created?: readonly string[]
  onClose: () => void
  onDone: (createdFolder?: string) => void
}

/** 整理面板的内容（在 Popup 内渲染）：新建 / 重命名为一个输入框，移动为文件夹列表。 */
export function MobileOrganizeBody({ op, paths, created = [], onClose, onDone }: MobileOrganizeBodyProps) {
  const { t } = useTranslation()
  const client = useApiClient()
  const [value, setValue] = useState(op.mode === 'rename' ? op.target.name : '')
  const [busy, setBusy] = useState(false)
  const [key] = useState(() => idem().idempotencyKey ?? '')
  const err = op.mode === 'move' || value === '' ? undefined : organizeNameError(op.mode, value)
  const run = async (v: string) => {
    if (op.mode !== 'move' && organizeNameError(op.mode, v)) return
    setBusy(true)
    try {
      const out = await submitOrganize(client, op, v, key)
      if (op.mode === 'mkdir') {
        const created = 'created' in out ? out.created : true
        Toast.show({ content: t(created ? 'assistantFiles.mkdirDone' : 'assistantFiles.mkdirExists', { path: v }) })
        onDone(v)
      } else {
        Toast.show({
          icon: 'success',
          content:
            op.mode === 'rename'
              ? t('assistantFiles.renameDone', { name: v })
              : t('assistantFiles.moveDone', { dir: v || t('assistantFiles.moveRoot') }),
        })
        onDone()
      }
    } catch (e) {
      Toast.show({ icon: 'fail', content: errorText(t, e) })
    } finally {
      setBusy(false)
    }
  }
  const title =
    op.mode === 'mkdir'
      ? t('assistantFiles.mkdir')
      : op.mode === 'rename'
        ? t('assistantFiles.renameTitle', { name: op.target.name })
        : t('assistantFiles.moveTitle', { name: op.target.name })
  return (
    <div data-zk="m-files-organize" data-mode={op.mode}>
      <div className="m-pad" style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2] }}>
        <strong style={{ flex: 1, overflowWrap: 'anywhere' }}>{title}</strong>
        <Button size="small" fill="none" onClick={onClose}>
          {t('common.cancel')}
        </Button>
      </div>
      {op.mode === 'move' ? (
        <List>
          {moveTargets(paths, op.target.path, created).map((d) => (
            <List.Item
              key={d || '/'}
              arrow
              data-action="m-files-move-to"
              data-dir={d}
              disabled={busy}
              onClick={() => void run(d)}
            >
              <span style={{ overflowWrap: 'anywhere' }}>{d || t('assistantFiles.moveRoot')}</span>
            </List.Item>
          ))}
        </List>
      ) : (
        <div className="m-pad" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
          <Input
            data-field={op.mode === 'mkdir' ? 'm-files-mkdir-name' : 'm-files-rename-name'}
            aria-label={op.mode === 'mkdir' ? t('assistantFiles.mkdirLabel') : t('assistantFiles.renameLabel')}
            placeholder={op.mode === 'mkdir' ? t('assistantFiles.mkdirHint') : ''}
            value={value}
            onChange={setValue}
            onEnterPress={() => void run(value)}
            clearable
          />
          <span
            style={{ fontSize: tokens.font.size.xs, color: err ? 'var(--adm-color-danger)' : 'var(--adm-color-weak)' }}
          >
            {err ? t(`assistantFiles.nameError.${err}`) : op.mode === 'mkdir' ? t('assistantFiles.mkdirHint') : ''}
          </span>
          <Button
            color="primary"
            block
            loading={busy}
            disabled={value === '' || err !== undefined}
            data-action="m-files-organize-ok"
            onClick={() => void run(value)}
          >
            {t('common.save')}
          </Button>
        </div>
      )}
    </div>
  )
}

/** 整理面板（底部弹出）。 */
export function MobileOrganizeSheet(props: Omit<MobileOrganizeBodyProps, 'op'> & { op: OrganizeOp | undefined }) {
  const { op, ...rest } = props
  const [shown, setShown] = useState(op)
  useEffect(() => {
    if (op) setShown(op)
  }, [op])
  return (
    <Popup visible={op !== undefined} onMaskClick={rest.onClose} destroyOnClose>
      {shown && <MobileOrganizeBody key={JSON.stringify(shown)} op={shown} {...rest} />}
    </Popup>
  )
}
