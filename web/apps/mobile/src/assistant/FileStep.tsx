// 手机端对话里的文件步骤（ADR-314）：与桌面同一套业务化标题（"读取 X（第 a–b 行，共 N 行）"、"修改了 X（+N / −M 行）"），
// 可展开查看改动差异或命中的文件（单列、等宽小字）。
import { assistantThread } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useLocalizedToolEntry } from './localizeTool.ts'

type ChatEntry = assistantThread.ChatEntry
const { fileToolTitle } = assistantThread

export function MobileFileStepTitle({ entry: raw }: { entry: ChatEntry }) {
  const { t } = useTranslation()
  const entry = useLocalizedToolEntry()(raw)
  const k = fileToolTitle(entry.file)
  return <span>{k ? t(k.key, k.params) : (entry.title ?? '')}</span>
}

export function MobileFileDetail({ entry }: { entry: ChatEntry }) {
  const { t } = useTranslation()
  const f = entry.file
  if (!f || f.error) return null
  if ((f.op === 'edit' || f.op === 'write') && f.diff) {
    const lines = f.diff.split('\n').filter((l) => !l.startsWith('--- a/') && !l.startsWith('+++ b/'))
    return (
      <details className="m-file-detail" data-zk="m-chat-file-diff">
        <summary>{t('assistantFile.showDiff')}</summary>
        <pre className="m-file-diff">
          {lines.map((l, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: 差异行顺序固定
            <div key={i} className={l.startsWith('+') ? 'm-diff-add' : l.startsWith('-') ? 'm-diff-del' : undefined}>
              {l === '' ? ' ' : l}
            </div>
          ))}
        </pre>
      </details>
    )
  }
  if (f.op === 'search' && f.files && f.files.length > 0) {
    return (
      <details className="m-file-detail" data-zk="m-chat-file-hits">
        <summary>{t('assistantFile.showHits', { count: f.files.length })}</summary>
        <ul>
          {f.files.map((h) => (
            <li key={h.path}>
              {h.path}
              {h.count !== undefined ? ` · ${t('assistantFile.hitCount', { count: h.count })}` : ''}
            </li>
          ))}
        </ul>
      </details>
    )
  }
  return null
}
