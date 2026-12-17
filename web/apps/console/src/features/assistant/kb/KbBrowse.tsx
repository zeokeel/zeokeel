// 知识库浏览（第 22.3 节）：左侧目录树与搜索，右侧页面正文与来源；手机上目录收进抽屉。
// 知识库管理员在这里新建、编辑、删除页面，查看历史版本并恢复。

import {
  CloudUploadOutlined,
  DeleteOutlined,
  EditOutlined,
  FileTextOutlined,
  HistoryOutlined,
  LinkOutlined,
  LockOutlined,
  PlusOutlined,
  UnorderedListOutlined,
} from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  buildKbTree,
  deleteKbPage,
  getKbPage,
  getKbSource,
  type KbDetail,
  type KbTreeNode,
  kbKey,
  kbPageKey,
  searchKnowledgeBases,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { copyText, cssVar, EmptyState, ErrorState, errorText, hairline, px, StatusTag, tokens } from '@zeokeel/ui'
import { App, Button, Drawer, Grid, Input, Modal, Skeleton, Spin, Tree } from 'antd'
import { useMemo, useState } from 'react'
import { useSearchParams } from 'react-router'
import { useDateTime } from '../../../shared/datetime.ts'
import { idem } from '../../../shared/useAction.ts'
import { KbHistoryDrawer } from './KbHistoryDrawer.tsx'
import { KbMarkdown } from './KbMarkdown.tsx'
import { KbPageEditor } from './KbPageEditor.tsx'
import { defaultPage, tidyKbContent } from './kbLogic.ts'

export function KbBrowse({ detail, onImport }: { detail: KbDetail; onImport?: () => void }) {
  const { t } = useTranslation()
  const screens = Grid.useBreakpoint()
  const narrow = !screens.md
  const [params, setParams] = useSearchParams()
  const [tocOpen, setTocOpen] = useState(false)
  const [query, setQuery] = useState('')
  const [editing, setEditing] = useState<{ path?: string } | undefined>()
  const admin = detail.kb.role === 'admin'
  const pages = detail.pages
  const current = params.get('page') ?? defaultPage(pages)
  const open = (path: string) => {
    const next = new URLSearchParams(params)
    next.set('page', path)
    setParams(next)
    setTocOpen(false)
  }
  // 整理进行中还没有页面：显示 "正在整理…"，不显示 "导入第一份资料"（B14，ADR-370）
  const compiling = ['queued', 'running'].includes(detail.lastCompile?.status ?? detail.kb.compileStatus ?? '')
  if (pages.length === 0 && compiling) {
    return (
      <div
        data-zk="kb-pages-compiling"
        role="status"
        style={{
          display: 'flex',
          flexDirection: 'column',
          alignItems: 'center',
          gap: tokens.space[2],
          padding: `${px(tokens.space[8])} ${px(tokens.space[4])}`,
          textAlign: 'center',
        }}
      >
        <Spin />
        <div style={{ fontSize: tokens.font.size.md, fontWeight: tokens.font.weight.medium }}>
          {t('knowledgeBase.browse.compiling')}
        </div>
        <div style={{ color: cssVar('color.textSecondary'), maxWidth: 420 }}>
          {t('knowledgeBase.browse.compilingHint')}
        </div>
      </div>
    )
  }
  if (pages.length === 0) {
    return (
      <>
        <EmptyState
          illustration="start"
          title={t(admin ? 'knowledgeBase.browse.emptyPagesAdmin' : 'knowledgeBase.browse.emptyPages')}
          description={admin ? undefined : t('knowledgeBase.browse.emptyPagesHint')}
          action={
            admin && onImport ? (
              <Button type="primary" icon={<CloudUploadOutlined />} onClick={onImport} data-action="kb-import-first">
                {t('knowledgeBase.browse.importFirst')}
              </Button>
            ) : undefined
          }
          secondary={
            admin ? (
              <Button type="link" icon={<PlusOutlined />} onClick={() => setEditing({})}>
                {t('knowledgeBase.page.new')}
              </Button>
            ) : undefined
          }
        />
        {editing && (
          <KbPageEditor
            kbId={detail.kb.id}
            onClose={(p) => {
              setEditing(undefined)
              if (p) open(p)
            }}
          />
        )}
      </>
    )
  }
  const side = (
    <KbSide
      detail={detail}
      current={current}
      query={query}
      onQuery={setQuery}
      onOpen={open}
      onNew={admin ? () => setEditing({}) : undefined}
    />
  )
  return (
    <div
      data-zk="kb-browse"
      style={{
        display: 'grid',
        gridTemplateColumns: narrow ? '1fr' : `minmax(${px(220)}, ${px(280)}) 1fr`,
        gap: tokens.space[5],
        alignItems: 'start',
      }}
    >
      {narrow ? (
        <>
          <Button
            icon={<UnorderedListOutlined />}
            data-action="kb-toc"
            onClick={() => setTocOpen(true)}
            style={{ justifySelf: 'start' }}
          >
            {t('knowledgeBase.browse.toc')}
          </Button>
          <Drawer open={tocOpen} placement="left" width="86%" title={detail.kb.name} onClose={() => setTocOpen(false)}>
            {side}
          </Drawer>
        </>
      ) : (
        <aside style={{ position: 'sticky', top: tokens.space[4] }}>{side}</aside>
      )}
      {current ? (
        <KbPageView
          kbId={detail.kb.id}
          path={current}
          admin={admin}
          onOpen={open}
          onEdit={(path) => setEditing({ path })}
        />
      ) : null}
      {editing && (
        <KbPageEditor
          kbId={detail.kb.id}
          path={editing.path}
          onClose={(p) => {
            setEditing(undefined)
            if (p) open(p)
          }}
        />
      )}
    </div>
  )
}

interface TreeItem {
  key: string
  title: string
  selectable: boolean
  children: TreeItem[]
}

function KbSide({
  detail,
  current,
  query,
  onQuery,
  onOpen,
  onNew,
}: {
  detail: KbDetail
  current?: string | undefined
  query: string
  onQuery: (q: string) => void
  onOpen: (path: string) => void
  onNew?: (() => void) | undefined
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const tree = useMemo(() => buildKbTree(detail.pages), [detail.pages])
  const q = query.trim()
  const search = useQuery({
    queryKey: ['platform.kb.search', detail.kb.id, q],
    enabled: q !== '',
    queryFn: ({ signal }) => searchKnowledgeBases(client, q, detail.kb.id, { signal }),
  })
  const toData = (nodes: KbTreeNode[]): TreeItem[] =>
    nodes.map((n) => ({ key: n.key, title: n.title, selectable: Boolean(n.page), children: toData(n.children) }))
  return (
    <div data-zk="kb-side" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
      <Input.Search
        allowClear
        data-zk="kb-search"
        placeholder={t('knowledgeBase.browse.search')}
        onSearch={(v) => onQuery(v)}
        onChange={(e) => {
          if (!e.target.value) onQuery('')
        }}
      />
      {q ? (
        search.isPending ? (
          <Skeleton active paragraph={{ rows: 3 }} />
        ) : search.isError ? (
          <ErrorState size="inline" error={search.error} onRetry={() => void search.refetch()} />
        ) : search.data.items.length === 0 ? (
          <EmptyState size="inline" illustration="search" title={t('knowledgeBase.browse.noResult')} />
        ) : (
          <ul data-zk="kb-search-results" style={{ listStyle: 'none', margin: 0, padding: 0 }}>
            {search.data.items.map((h) => (
              <li key={h.path}>
                <button
                  type="button"
                  className="zk-kb-hit"
                  onClick={() => onOpen(h.path)}
                  style={{
                    display: 'block',
                    width: '100%',
                    textAlign: 'left',
                    padding: px(tokens.space[2]),
                    border: 0,
                    borderBottom: hairline(cssVar('color.split')),
                    background: 'transparent',
                    color: 'inherit',
                    cursor: 'pointer',
                    font: 'inherit',
                  }}
                >
                  <div style={{ fontWeight: tokens.font.weight.medium }}>{h.title}</div>
                  <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}>
                    {h.snippet || h.summary}
                  </div>
                </button>
              </li>
            ))}
          </ul>
        )
      ) : (
        <Tree
          data-zk="kb-tree"
          blockNode
          defaultExpandAll
          selectedKeys={current ? [current] : []}
          treeData={toData(tree)}
          onSelect={(keys) => {
            const k = keys[0]
            if (typeof k === 'string') onOpen(k)
          }}
        />
      )}
      {onNew && (
        <Button icon={<PlusOutlined />} data-action="kb-page-new" onClick={onNew}>
          {t('knowledgeBase.page.new')}
        </Button>
      )}
    </div>
  )
}

function KbPageView({
  kbId,
  path,
  admin,
  onOpen,
  onEdit,
}: {
  kbId: string
  path: string
  admin: boolean
  onOpen: (path: string) => void
  onEdit: (path: string) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const fmt = useDateTime()
  const { message, modal } = App.useApp()
  const [history, setHistory] = useState(false)
  const [sourceId, setSourceId] = useState<string>()
  const q = useQuery({
    queryKey: kbPageKey(kbId, path),
    queryFn: ({ signal }) => getKbPage(client, kbId, path, { signal }),
  })
  if (q.isPending) return <Skeleton active />
  if (q.isError) {
    const missing = (q.error as { code?: string })?.code === 'not_found'
    return missing ? (
      <EmptyState
        illustration="search"
        title={t('knowledgeBase.browse.pageMissing')}
        action={
          path !== 'index' ? (
            <Button onClick={() => onOpen('index')}>{t('knowledgeBase.browse.toIndex')}</Button>
          ) : undefined
        }
      />
    ) : (
      <ErrorState error={q.error} onRetry={() => void q.refetch()} />
    )
  }
  const p = q.data
  const who = p.editedBy === 'ai' ? t('knowledgeBase.browse.ai') : p.editorName || t('knowledgeBase.browse.ai')
  const del = () =>
    modal.confirm({
      title: t('knowledgeBase.page.deleteConfirm', { title: p.title }),
      content: t('knowledgeBase.page.deleteHint'),
      okText: t('knowledgeBase.page.delete'),
      okButtonProps: { danger: true, 'data-action': 'kb-page-delete-ok' } as never,
      onOk: async () => {
        try {
          await deleteKbPage(client, kbId, p.path, idem())
          void message.success(t('knowledgeBase.page.deleted'))
          void qc.invalidateQueries({ queryKey: kbKey(kbId) })
          onOpen('index')
        } catch (e) {
          void message.error(errorText(t, e))
        }
      },
    })
  const copy = () => {
    void copyText(`${window.location.origin}/assistant/knowledge/${kbId}?page=${encodeURIComponent(p.path)}`).then(
      (ok) => ok && message.success(t('knowledgeBase.browse.copied')),
    )
  }
  return (
    <article
      data-zk="kb-page-view"
      data-path={p.path}
      style={{
        minWidth: 0,
        padding: px(tokens.space[5]),
        border: hairline(cssVar('color.border')),
        borderRadius: tokens.radius.card,
        background: cssVar('color.bgContainer'),
      }}
    >
      <header
        style={{
          display: 'flex',
          alignItems: 'flex-start',
          gap: tokens.space[3],
          flexWrap: 'wrap',
          marginBottom: tokens.space[3],
        }}
      >
        <div style={{ flex: 1, minWidth: 200 }}>
          <h2 style={{ margin: 0, fontSize: tokens.font.size.lg, lineHeight: `${tokens.font.lineHeight.lg}px` }}>
            {p.title}
          </h2>
          <div
            style={{
              marginTop: tokens.space[1],
              fontSize: tokens.font.size.xs,
              color: cssVar('color.textTertiary'),
              display: 'flex',
              gap: tokens.space[2],
              flexWrap: 'wrap',
              alignItems: 'center',
            }}
          >
            <span data-zk="kb-page-meta">{t('knowledgeBase.browse.updatedBy', { who, time: fmt(p.updatedAt) })}</span>
            {admin && <span>· {t('knowledgeBase.browse.version', { version: p.version })}</span>}
            {p.locked && (
              <StatusTag
                tone="neutral"
                title={t('knowledgeBase.browse.lockedHint')}
                label={
                  <>
                    <LockOutlined aria-hidden /> {t('knowledgeBase.browse.locked')}
                  </>
                }
              />
            )}
            {admin && p.humanEditedAt && <StatusTag tone="accent" label={t('knowledgeBase.browse.humanEdited')} />}
          </div>
        </div>
        <div style={{ display: 'flex', gap: tokens.space[1], flexWrap: 'wrap' }}>
          <Button
            size="small"
            type="text"
            icon={<LinkOutlined />}
            aria-label={t('knowledgeBase.browse.copyLink')}
            title={t('knowledgeBase.browse.copyLink')}
            onClick={copy}
          />
          {admin && (
            <>
              <Button size="small" icon={<EditOutlined />} data-action="kb-page-edit" onClick={() => onEdit(p.path)}>
                {t('knowledgeBase.page.edit')}
              </Button>
              <Button
                size="small"
                icon={<HistoryOutlined />}
                data-action="kb-page-history"
                onClick={() => setHistory(true)}
              >
                {t('knowledgeBase.page.history')}
              </Button>
              {p.path !== 'index' && (
                <Button
                  size="small"
                  danger
                  type="text"
                  icon={<DeleteOutlined />}
                  data-action="kb-page-delete"
                  aria-label={t('knowledgeBase.page.delete')}
                  title={t('knowledgeBase.page.delete')}
                  onClick={del}
                />
              )}
            </>
          )}
        </div>
      </header>
      {p.summary && <p style={{ color: cssVar('color.textSecondary'), marginTop: 0 }}>{p.summary}</p>}
      <KbMarkdown text={tidyKbContent(p.content, p.title)} kbId={kbId} />
      <section
        data-zk="kb-page-sources"
        style={{ marginTop: tokens.space[6], paddingTop: tokens.space[3], borderTop: hairline(cssVar('color.split')) }}
      >
        <h3 style={{ fontSize: tokens.font.size.base, margin: `0 0 ${px(tokens.space[2])}` }}>
          {t('knowledgeBase.browse.sourcesTitle')}
        </h3>
        {p.sources.length === 0 ? (
          <div style={{ color: cssVar('color.textTertiary'), fontSize: tokens.font.size.xs }}>
            {t('knowledgeBase.browse.noSources')}
          </div>
        ) : (
          <ul style={{ margin: 0, paddingLeft: tokens.space[5] }}>
            {p.sources.map((s) => (
              <li key={s.id}>
                <Button
                  type="link"
                  size="small"
                  icon={<FileTextOutlined />}
                  style={{ paddingInline: 0 }}
                  onClick={() => setSourceId(s.id)}
                >
                  {s.title}
                </Button>
              </li>
            ))}
          </ul>
        )}
      </section>
      {history && <KbHistoryDrawer kbId={kbId} path={p.path} onClose={() => setHistory(false)} />}
      {sourceId && <KbSourceText id={sourceId} onClose={() => setSourceId(undefined)} />}
    </article>
  )
}

/** 资料原文（抽取的文字）。 */
export function KbSourceText({ id, onClose }: { id: string; onClose: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({
    queryKey: ['platform.kb.source.get', id],
    queryFn: ({ signal }) => getKbSource(client, id, false, { signal }),
  })
  return (
    <Modal
      open
      title={q.data?.title ?? t('knowledgeBase.browse.sourceTitle')}
      footer={null}
      onCancel={onClose}
      width={760}
    >
      {q.isPending ? (
        <Skeleton active />
      ) : q.isError ? (
        <ErrorState size="inline" error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <pre
          data-zk="kb-source-text"
          style={{ whiteSpace: 'pre-wrap', maxHeight: '60vh', overflow: 'auto', font: 'inherit', margin: 0 }}
        >
          {q.data.text}
        </pre>
      )}
    </Modal>
  )
}
