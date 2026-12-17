import { useTranslation } from '@zeokeel/i18n'
import { cssVar } from '@zeokeel/ui'
import { useState } from 'react'
import { FilePreviewDrawer, type PreviewTarget } from './FilePreviewDrawer.tsx'

const SANDBOX_WORKSPACE = '/mnt/workspace/'

/** 沙箱内绝对路径转成相对工作区的路径（命令完整输出、网页全文给模型的是 /mnt/workspace/… 路径）。 */
export function workspaceRelPath(p: string): string {
  return p.startsWith(SANDBOX_WORKSPACE) ? p.slice(SANDBOX_WORKSPACE.length) : p.replace(/^\/+/, '')
}

/**
 * 命令输出被截断时的"查看完整输出"（ADR-360）：完整输出保存在助理的归档区（.zeokeel/runs/…，"我的文件"里不显示），
 * 点开在预览侧栏里只读查看、可下载；不把内部路径当正文显示。
 */
export function FullOutputLink({ path }: { path: string }) {
  const { t } = useTranslation()
  const rel = workspaceRelPath(path)
  const [target, setTarget] = useState<PreviewTarget | undefined>()
  return (
    <span style={{ color: cssVar('color.textTertiary') }}>
      {t('workspaceTidy.fullOutputSaved')}
      {' · '}
      <button
        type="button"
        className="zk-step-link"
        data-action="step-full-output"
        data-path={rel}
        onClick={() => setTarget({ path: rel, name: rel.split('/').at(-1) ?? rel })}
      >
        {t('workspaceTidy.viewFullOutput')}
      </button>
      <FilePreviewDrawer target={target} onClose={() => setTarget(undefined)} />
    </span>
  )
}
