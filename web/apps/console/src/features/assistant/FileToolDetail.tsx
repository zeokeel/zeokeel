// 对话步骤里的文件工具（ADR-311～314）："读取 X（第 a–b 行，共 N 行）"、"在工作区搜索 'xxx'（N 处）"、
// "修改了 X（+N / −M 行）"，可展开查看改动差异或命中的文件。桌面与手机同一组件。

import { assistantThread } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, tokens } from '@zeokeel/ui'
import type { ChatEntry } from './personalAssistant.ts'

const { fileToolTitle } = assistantThread

/** 步骤标题：文件步骤在结果到达后改写为业务化标题，其余原样。 */
export function FileToolTitle({ entry, fallback }: { entry: ChatEntry; fallback: string }) {
  const { t } = useTranslation()
  const k = fileToolTitle(entry.file)
  return <>{k ? t(k.key, k.params) : (entry.title ?? fallback)}</>
}

const summaryStyle = { cursor: 'pointer', color: cssVar('color.textTertiary') }

function diffLineColor(line: string): string | undefined {
  if (line.startsWith('+++') || line.startsWith('---')) return cssVar('color.textTertiary')
  if (line.startsWith('+')) return cssVar('color.success')
  if (line.startsWith('-')) return cssVar('color.error')
  if (line.startsWith('@@')) return cssVar('color.textTertiary')
  return undefined
}

/** 可展开的详情：修改 / 写入显示差异（新增绿色、删除红色），搜索列出命中的文件。 */
export function FileToolDetail({ entry }: { entry: ChatEntry }) {
  const { t } = useTranslation()
  const f = entry.file
  if (!f || f.error) return null
  if ((f.op === 'edit' || f.op === 'write') && f.diff) {
    // 去掉 "--- a/…" "+++ b/…" 两行文件头（内部路径），保留改动内容
    const lines = f.diff.split('\n').filter((l) => !l.startsWith('--- a/') && !l.startsWith('+++ b/'))
    return (
      <details data-zk="chat-file-diff" style={{ width: '100%' }}>
        <summary style={summaryStyle}>{t('assistantFile.showDiff')}</summary>
        <pre
          style={{
            margin: `${tokens.space[1]}px 0 0`,
            padding: tokens.space[2],
            maxHeight: 320,
            overflow: 'auto',
            background: cssVar('color.bgLayout'),
            borderRadius: tokens.radius.control,
            fontSize: tokens.font.size.xs,
            lineHeight: 1.5,
            whiteSpace: 'pre-wrap',
            wordBreak: 'break-all',
          }}
        >
          {lines.map((l, i) => (
            // 差异行顺序固定，下标作 key 即可
            // biome-ignore lint/suspicious/noArrayIndexKey: 静态列表
            <div key={i} style={{ color: diffLineColor(l) }}>
              {l === '' ? ' ' : l}
            </div>
          ))}
        </pre>
      </details>
    )
  }
  if (f.op === 'search' && f.files && f.files.length > 0) {
    return (
      <details data-zk="chat-file-hits" style={{ width: '100%' }}>
        <summary style={summaryStyle}>{t('assistantFile.showHits', { count: f.files.length })}</summary>
        <ul style={{ margin: `${tokens.space[1]}px 0 0`, paddingInlineStart: tokens.space[5] }}>
          {f.files.map((h) => (
            <li key={h.path} style={{ marginBottom: tokens.space[1], wordBreak: 'break-all' }}>
              {h.path}
              {h.count !== undefined && (
                <span style={{ color: cssVar('color.textTertiary'), marginInlineStart: tokens.space[2] }}>
                  {t('assistantFile.hitCount', { count: h.count })}
                  {h.line !== undefined ? ` · ${t('assistantFile.lineAt', { line: h.line })}` : ''}
                </span>
              )}
            </li>
          ))}
        </ul>
      </details>
    )
  }
  return null
}
