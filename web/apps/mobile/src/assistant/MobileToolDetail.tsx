// 手机端工具详情（复走查）：与桌面同口径的联网来源 / 网页信息、MCP 失败原因与检查连接入口、
// 浏览器动作详情，以及连接器未开通等步骤提示。桌面组件在 console 包内，手机端加载不到，这里用移动端样式单独呈现。
import { assistantThread } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { Link } from 'react-router'

type ChatEntry = assistantThread.ChatEntry
type WebSource = assistantThread.ThreadWebSource | { title: string; url: string; publishedAt?: string | undefined }

function MobileSourceList({ sources }: { sources: readonly WebSource[] }) {
  return (
    <ol className="m-tool-links">
      {sources.map((s) => (
        <li key={s.url}>
          <a href={s.url} target="_blank" rel="noopener noreferrer">
            {s.title}
          </a>
          {s.publishedAt && <span className="m-tool-meta">{s.publishedAt.slice(0, 10)}</span>}
        </li>
      ))}
    </ol>
  )
}

/** 回复顶部的引用来源入口：与桌面同口径，显示「有 N 个来源」，点开列出链接。 */
export function MobileReplyCitations({ entry }: { entry: ChatEntry }) {
  const { t } = useTranslation()
  const sources = entry.citations ?? []
  if (sources.length === 0) return null
  return (
    <details className="m-citations" data-zk="m-chat-citations">
      <summary data-zk="m-chat-citations-summary">
        {t('assistantSteps.toolDetail.citationsTop', { count: sources.length })}
        <span aria-hidden="true">▾</span>
      </summary>
      <MobileSourceList sources={sources} />
    </details>
  )
}

/** 联网工具：搜索来源 / 读取网页；与桌面 WebToolDetail 同样只显示 http(s) 链接。 */
export function MobileWebDetail({ entry }: { entry: ChatEntry }) {
  const { t } = useTranslation()
  const w = entry.web
  if (!w) return null
  if (w.kind === 'search') {
    const sources = w.sources ?? []
    if (sources.length === 0) {
      return entry.toolStatus === 'ok' ? (
        <span className="m-tool-note" data-zk="m-chat-web-sources">
          {t('assistantSteps.toolDetail.webNoSources')}
        </span>
      ) : null
    }
    return (
      <details className="m-tool-detail" data-zk="m-chat-web-sources">
        <summary>{t('assistantSteps.toolDetail.webSources', { count: sources.length })}</summary>
        <MobileSourceList sources={sources} />
      </details>
    )
  }
  if (!w.url) return null
  return (
    <details className="m-tool-detail" data-zk="m-chat-web-page">
      <summary>
        {t('assistantSteps.toolDetail.webPage')}
        {typeof w.status === 'number' ? ` · ${t('assistantSteps.toolDetail.webStatus', { status: w.status })}` : ''}
        {w.binary ? ` · ${t('assistantSteps.toolDetail.webBinary')}` : ''}
      </summary>
      <a href={w.url} target="_blank" rel="noopener noreferrer">
        {w.url}
      </a>
    </details>
  )
}

/** MCP 失败原因与“去检查这个连接”；移动端对应页面是“连接器”页。 */
export function MobileMcpDetail({ entry }: { entry: ChatEntry }) {
  const { t } = useTranslation()
  if (!entry.mcp?.error) return null
  return (
    <div className="m-tool-detail" data-zk="m-step-mcp-error">
      <span className="m-tool-error">{entry.mcp.error}</span>
      <Link to="/me/connectors" data-action="m-mcp-check">
        {t('assistantSteps.mcpCheck')}
      </Link>
    </div>
  )
}

/** 浏览器动作：网站、目的、页面与地址；只展示后端给的业务信息。 */
export function MobileBrowserDetail({ entry }: { entry: ChatEntry }) {
  const { t } = useTranslation()
  const b = entry.browser
  if (!b || b.connect) return null
  const site = b.site ?? b.title ?? b.url
  if (!site) return null
  const rows: Array<[string, string]> = []
  if (b.purpose) rows.push([t('assistantSteps.toolDetail.browserPurpose'), b.purpose])
  if (b.title) rows.push([t('assistantSteps.toolDetail.browserPage'), b.title])
  if (b.url) rows.push([t('assistantSteps.toolDetail.browserUrl'), b.url])
  return (
    <details className="m-tool-detail" data-zk="m-chat-browser-detail">
      <summary>{t('assistantSteps.toolDetail.browserSite', { site })}</summary>
      {rows.length > 0 && (
        <dl className="m-tool-kv">
          {rows.map(([k, v]) => (
            <div key={k} style={{ display: 'contents' }}>
              <dt>{k}</dt>
              <dd>
                {k === t('assistantSteps.toolDetail.browserUrl') ? (
                  <a href={v} target="_blank" rel="noopener noreferrer">
                    {v}
                  </a>
                ) : (
                  v
                )}
              </dd>
            </div>
          ))}
        </dl>
      )}
    </details>
  )
}

const NOTICE_KEYS = {
  not_enabled: 'assistantSteps.toolDetail.connectorNotEnabled',
  off: 'assistantSteps.toolDetail.connectorOff',
  wechat: 'assistantSteps.toolDetail.connectorWechat',
  reauth: 'assistantSteps.toolDetail.connectorReauth',
} as const

/** 处理过程里需要员工知道的连接器状态（公司未开通 / 被关闭 / 微信内不能授权 / 授权过期），同一连接器只提示一次。 */
export function MobileConnectorNotices({ steps }: { steps: ReadonlyArray<ChatEntry> }) {
  const { t } = useTranslation()
  const notices = assistantThread.connectorStepNotices(steps)
  if (notices.length === 0) return null
  return (
    <div className="m-tool-notices" data-zk="connector-step-notices">
      {notices.map((n) => (
        <div key={n.key} className="m-tool-notice" data-zk="connector-step-notice" data-kind={n.kind}>
          <span>{t(NOTICE_KEYS[n.kind], { title: n.title })}</span>
          {n.kind === 'off' && (
            <Link to="/me/connectors" data-action="m-connector-notice-open">
              {t('assistantSteps.toolDetail.openConnectors')}
            </Link>
          )}
          {n.kind === 'reauth' && n.url && (
            <Link to={n.url} data-action="m-connector-notice-reauth">
              {t('assistantSteps.toolDetail.reauthLink')}
            </Link>
          )}
        </div>
      ))}
    </div>
  )
}
