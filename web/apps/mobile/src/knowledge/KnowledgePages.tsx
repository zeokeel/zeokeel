// 手机端知识库（第 22.3 节；U14，ADR-370）：与桌面同一地址 /assistant/knowledge[/:kbId?page=]，用手机版外壳。
// 员工只读浏览：知识库列表 → 页面正文（目录收在弹层里、库内搜索、来源资料）。导入、编辑、授权在电脑上。

import { useQuery } from '@tanstack/react-query'
import {
  buildKbTree,
  getKbPage,
  getKnowledgeBase,
  KB_INDEX_PATH,
  KB_LIST_KEY,
  type KbTreeNode,
  kbKey,
  kbPageKey,
  kbWikiLinks,
  listKnowledgeBases,
  searchKnowledgeBases,
  tidyKbContent,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { EmptyState, Markdown, StatusTag, tokens, useDateTimeFormat, ZkNavigationProvider } from '@zeokeel/ui'
import { Button, List, Popup, SearchBar, SpinLoading } from 'antd-mobile'
import { useMemo, useState } from 'react'
import { useNavigate, useParams, useSearchParams } from 'react-router'
import { ErrorView, Loading, Page } from '../layout/Page.tsx'
import { BASENAME } from '../paths.ts'

const enc = encodeURIComponent

export function MobileKbListPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const navigate = useNavigate()
  const q = useQuery({ queryKey: KB_LIST_KEY, queryFn: ({ signal }) => listKnowledgeBases(client, { signal }) })
  const items = q.data?.items ?? []
  const anyAdmin = items.some((k) => k.role === 'admin')
  return (
    <Page title={t('mobileMe.kb')}>
      <div data-zk="m-kb-list">
        <div className="m-pad" style={{ color: 'var(--adm-color-weak)' }}>
          {t('mobileMe.kbIntro')}
          {anyAdmin && <div style={{ marginTop: tokens.space[1] }}>{t('mobileMe.kbAdminNote')}</div>}
        </div>
        {q.error && !q.data ? (
          <ErrorView error={q.error} onRetry={() => void q.refetch()} />
        ) : q.isPending ? (
          <Loading />
        ) : items.length === 0 ? (
          <EmptyState
            illustration="inbox"
            size="compact"
            title={t('mobileMe.kbEmpty')}
            description={t('mobileMe.kbEmptyHint')}
          />
        ) : (
          <List>
            {items.map((k) => (
              <List.Item
                key={k.id}
                data-zk="m-kb-item"
                arrowIcon
                onClick={() => navigate(`/assistant/knowledge/${enc(k.id)}`)}
                description={
                  <span style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
                    {k.description && <span style={{ overflowWrap: 'anywhere' }}>{k.description}</span>}
                    <span
                      style={{ display: 'inline-flex', gap: tokens.space[2], alignItems: 'center', flexWrap: 'wrap' }}
                    >
                      <span>{t('mobileMe.kbPages', { count: k.pages })}</span>
                      {k.role === 'admin' && <StatusTag tone="accent">{t('mobileMe.kbManage')}</StatusTag>}
                    </span>
                  </span>
                }
              >
                {k.name}
              </List.Item>
            ))}
          </List>
        )}
      </div>
    </Page>
  )
}

function flatten(nodes: KbTreeNode[], depth = 0): Array<{ node: KbTreeNode; depth: number }> {
  return nodes.flatMap((n) => [{ node: n, depth }, ...flatten(n.children, depth + 1)])
}

export function MobileKbPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const { kbId = '' } = useParams()
  const [params, setParams] = useSearchParams()
  const [toc, setToc] = useState(false)
  const [query, setQuery] = useState('')
  const q = useQuery({
    queryKey: kbKey(kbId),
    queryFn: ({ signal }) => getKnowledgeBase(client, kbId, { signal }),
    refetchInterval: (query) => {
      const d = query.state.data
      const s = d?.lastCompile?.status ?? d?.kb.compileStatus
      return d && d.pages.length === 0 && (s === 'queued' || s === 'running') ? 3000 : false
    },
  })
  const pages = q.data?.pages ?? []
  const tree = useMemo(() => flatten(buildKbTree(pages)), [pages])
  const current =
    params.get('page') ??
    (pages.some((p) => p.path === KB_INDEX_PATH)
      ? KB_INDEX_PATH
      : [...pages].sort((a, b) => a.path.localeCompare(b.path))[0]?.path)
  const open = (path: string) => {
    const next = new URLSearchParams(params)
    next.set('page', path)
    setParams(next)
    setToc(false)
    setQuery('')
  }
  const missing = (q.error as { code?: string } | null)?.code === 'not_found'
  let body: React.ReactNode
  if (q.isPending) body = <Loading />
  else if (q.error && !q.data)
    body = missing ? (
      <EmptyState illustration="search" size="compact" title={t('mobileMe.kbNotFound')} />
    ) : (
      <ErrorView error={q.error} onRetry={() => void q.refetch()} />
    )
  else if (pages.length === 0) {
    const s = q.data?.lastCompile?.status ?? q.data?.kb.compileStatus
    body =
      s === 'queued' || s === 'running' ? (
        <div
          className="m-pad"
          data-zk="m-kb-compiling"
          role="status"
          style={{ textAlign: 'center', paddingTop: tokens.space[12] }}
        >
          <SpinLoading style={{ margin: '0 auto 12px' }} />
          <div style={{ fontWeight: tokens.font.weight.medium }}>{t('mobileMe.kbCompiling')}</div>
          <div style={{ color: 'var(--adm-color-weak)', marginTop: tokens.space[1] }}>
            {t('mobileMe.kbCompilingHint')}
          </div>
        </div>
      ) : (
        <EmptyState
          illustration="start"
          size="compact"
          title={t('mobileMe.kbEmptyPages')}
          description={t('mobileMe.kbEmptyPagesHint')}
        />
      )
  } else
    body = (
      <>
        <div className="m-pad" style={{ display: 'flex', gap: tokens.space[2], alignItems: 'center' }}>
          <div style={{ flex: 1, minWidth: 0 }} data-zk="m-kb-search">
            <SearchBar placeholder={t('mobileMe.kbSearch')} value={query} onChange={setQuery} />
          </div>
          <Button size="small" data-action="m-kb-toc" onClick={() => setToc(true)}>
            {t('mobileMe.kbToc')}
          </Button>
        </div>
        {query.trim() ? (
          <KbSearchResults kbId={kbId} query={query.trim()} onOpen={open} />
        ) : current ? (
          <KbArticle kbId={kbId} path={current} onOpen={open} />
        ) : null}
        <Popup visible={toc} onMaskClick={() => setToc(false)} position="left" bodyStyle={{ width: '86vw' }}>
          <div style={{ height: '100%', overflowY: 'auto' }}>
            <List header={q.data?.kb.name}>
              {tree.map(({ node, depth }) => (
                <List.Item
                  key={node.key}
                  data-zk="m-kb-toc-item"
                  disabled={!node.page}
                  onClick={node.page ? () => open(node.key) : undefined}
                  style={{
                    paddingLeft: tokens.space[3] + depth * 16,
                    fontWeight: node.key === current ? 600 : undefined,
                  }}
                >
                  {node.title}
                </List.Item>
              ))}
            </List>
          </div>
        </Popup>
      </>
    )
  return (
    <Page title={q.data?.kb.name ?? t('mobileMe.kb')}>
      <div data-zk="m-kb-page">{body}</div>
    </Page>
  )
}

function KbSearchResults({ kbId, query, onOpen }: { kbId: string; query: string; onOpen: (p: string) => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({
    queryKey: ['platform.kb.search', kbId, query],
    queryFn: ({ signal }) => searchKnowledgeBases(client, query, kbId, { signal }),
  })
  if (q.isPending) return <Loading />
  if (q.error) return <ErrorView error={q.error} onRetry={() => void q.refetch()} />
  if (q.data.items.length === 0)
    return <EmptyState illustration="search" size="compact" title={t('mobileMe.kbNoResult')} />
  return (
    <List data-zk="m-kb-results">
      {q.data.items.map((h) => (
        <List.Item key={h.path} description={h.snippet || h.summary} onClick={() => onOpen(h.path)}>
          {h.title}
        </List.Item>
      ))}
    </List>
  )
}

function KbArticle({ kbId, path, onOpen }: { kbId: string; path: string; onOpen: (p: string) => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const navigate = useNavigate()
  const f = useDateTimeFormat()
  const q = useQuery({
    queryKey: kbPageKey(kbId, path),
    queryFn: ({ signal }) => getKbPage(client, kbId, path, { signal }),
  })
  if (q.isPending) return <Loading />
  if (q.error) {
    const missing = (q.error as { code?: string }).code === 'not_found'
    return missing ? (
      <EmptyState
        illustration="search"
        size="compact"
        title={t('mobileMe.kbPageMissing')}
        {...(path !== KB_INDEX_PATH
          ? { action: <Button onClick={() => onOpen(KB_INDEX_PATH)}>{t('mobileMe.kbToIndex')}</Button> }
          : {})}
      />
    ) : (
      <ErrorView error={q.error} onRetry={() => void q.refetch()} />
    )
  }
  const p = q.data
  const who = p.editedBy === 'human' && p.editorName ? p.editorName : t('mobileMe.kbAi')
  return (
    <article className="m-pad" data-zk="m-kb-article" data-path={p.path} style={{ overflowWrap: 'anywhere' }}>
      <h2 style={{ margin: '4px 0', fontSize: tokens.font.size.lg, lineHeight: 1.4 }}>{p.title}</h2>
      <div style={{ color: 'var(--adm-color-weak)', fontSize: tokens.font.size.xs, marginBottom: tokens.space[2] }}>
        {t('mobileMe.kbUpdated', { who, time: f.dateTime(p.updatedAt) })}
      </div>
      {p.summary && <p style={{ color: 'var(--adm-color-text-secondary)', marginTop: 0 }}>{p.summary}</p>}
      <ZkNavigationProvider navigate={(to) => void navigate(to)} basename={BASENAME}>
        <Markdown text={kbWikiLinks(tidyKbContent(p.content, p.title), kbId)} />
      </ZkNavigationProvider>
      <section
        style={{
          marginTop: tokens.space[6],
          paddingTop: tokens.space[3],
          borderTop: '1px solid var(--adm-color-border)',
        }}
      >
        <h3 style={{ fontSize: 15, margin: '0 0 8px' }}>{t('mobileMe.kbSources')}</h3>
        {p.sources.length === 0 ? (
          <div style={{ color: 'var(--adm-color-weak)', fontSize: tokens.font.size.xs }}>
            {t('mobileMe.kbNoSources')}
          </div>
        ) : (
          <ul style={{ margin: 0, paddingLeft: tokens.space[5] }}>
            {p.sources.map((s) => (
              <li key={s.id}>{s.title}</li>
            ))}
          </ul>
        )}
      </section>
    </article>
  )
}
