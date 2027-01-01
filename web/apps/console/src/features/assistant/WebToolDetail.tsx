// 对话步骤里的联网工具（ADR-271～273）："搜索：xxx（N 条结果）" / "读取网页：标题"，可展开查看来源链接（新窗口打开）。

import type { assistantThread } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, hairline, px, tokens } from '@zeokeel/ui'
import type { ChatEntry } from './personalAssistant.ts'

/** 步骤标题：联网步骤在结果到达后补上条数 / 网页标题，其余原样。 */
export function WebToolTitle({ entry, fallback }: { entry: ChatEntry; fallback: string }) {
  const { t } = useTranslation()
  const w = entry.web
  if (w?.kind === 'search' && w.query && typeof w.count === 'number') {
    return <>{t('assistantWeb.searchTitle', { query: w.query, count: w.count })}</>
  }
  if (w?.kind === 'fetch' && (w.title || w.site)) {
    return <>{t('assistantWeb.fetchTitle', { name: w.title ?? w.site ?? '' })}</>
  }
  return <>{entry.title ?? fallback}</>
}

const linkStyle = { color: cssVar('color.primary'), wordBreak: 'break-all' as const }

/** 来源链接列表（标题链接、新窗口打开，有发布时间时显示日期）：联网步骤与回复引用共用。 */
function WebSourceList({ sources }: { sources: readonly assistantThread.ThreadWebSource[] }) {
  return (
    <ol style={{ margin: `${tokens.space[1]}px 0 0`, paddingInlineStart: tokens.space[5] }}>
      {sources.map((s) => (
        <li key={s.url} style={{ marginBottom: tokens.space[1] }}>
          <a href={s.url} target="_blank" rel="noopener noreferrer" style={linkStyle}>
            {s.title}
          </a>
          {s.publishedAt && (
            <span style={{ color: cssVar('color.textTertiary'), marginInlineStart: tokens.space[2] }}>
              {s.publishedAt.slice(0, 10)}
            </span>
          )}
        </li>
      ))}
    </ol>
  )
}

/** 回复顶部醒目的引用来源入口（模型自带搜索的 citations，ADR-481）：可展开，没有引用时不显示。 */
export function ReplyCitations({ entry }: { entry: ChatEntry }) {
  const { t } = useTranslation()
  const sources = entry.citations ?? []
  if (sources.length === 0) return null
  return (
    <details
      data-zk="chat-citations"
      style={{ width: '100%', marginBottom: tokens.space[2], fontSize: tokens.font.size.compact }}
    >
      <summary
        data-zk="chat-citations-summary"
        style={{
          display: 'inline-flex',
          alignItems: 'center',
          gap: px(tokens.space[1]),
          padding: `${px(tokens.space[1])} ${px(tokens.space[2])}`,
          border: hairline(cssVar('color.primary')),
          borderRadius: tokens.radius.tag,
          background: cssVar('color.primaryBgSubtle'),
          color: cssVar('color.primary'),
          fontSize: tokens.font.size.xs,
          fontWeight: tokens.font.weight.medium,
          cursor: 'pointer',
          listStyle: 'none',
        }}
      >
        {t('assistantSteps.toolDetail.citationsTop', { count: sources.length })}
        <span aria-hidden="true">▾</span>
      </summary>
      <WebSourceList sources={sources} />
    </details>
  )
}

/** 可展开的来源：搜索列出标题链接与发布时间；读取网页给出地址与状态码。 */
export function WebToolDetail({ entry }: { entry: ChatEntry }) {
  const { t } = useTranslation()
  const w = entry.web
  if (!w) return null
  if (w.kind === 'search') {
    const sources = w.sources ?? []
    if (sources.length === 0) {
      return entry.toolStatus === 'ok' ? (
        <span data-zk="chat-web-sources" style={{ color: cssVar('color.textTertiary') }}>
          {t('assistantWeb.noSources')}
        </span>
      ) : null
    }
    return (
      <details data-zk="chat-web-sources" style={{ width: '100%' }}>
        <summary style={{ cursor: 'pointer', color: cssVar('color.textTertiary') }}>
          {t('assistantWeb.sources', { count: sources.length })}
        </summary>
        <WebSourceList sources={sources} />
      </details>
    )
  }
  if (!w.url) return null
  return (
    <details data-zk="chat-web-page" style={{ width: '100%' }}>
      <summary style={{ cursor: 'pointer', color: cssVar('color.textTertiary') }}>
        {t('assistantWeb.page')}
        {typeof w.status === 'number' ? ` · ${t('assistantWeb.status', { status: w.status })}` : ''}
        {w.binary ? ` · ${t('assistantWeb.binary')}` : ''}
      </summary>
      <div style={{ marginTop: tokens.space[1] }}>
        <a href={w.url} target="_blank" rel="noopener noreferrer" style={linkStyle}>
          {w.url}
        </a>
      </div>
    </details>
  )
}
