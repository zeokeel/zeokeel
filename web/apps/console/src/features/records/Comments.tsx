import { useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import type { CommentItem, CommentListOutput, OrgSearchOutput } from '@zeokeel/api-client'
import { commentSegments, mentionsIn, type Thread, threadComments } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient, useUserNames } from '@zeokeel/renderer'
import { ConfirmButton, EmptyState, ErrorState, tokens } from '@zeokeel/ui'
import { Button, List, Mentions, Space, Typography } from 'antd'
import { useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'

const MAX = 10000

function Body({ c, name }: { c: CommentItem; name: (id: string) => string }) {
  const { t } = useTranslation()
  if (c.deleted) return <Typography.Text type="secondary">{t('comments.deleted')}</Typography.Text>
  const segs = commentSegments(c.body, (c.mentions ?? []).map(name))
  return (
    <Typography.Paragraph style={{ whiteSpace: 'pre-wrap', margin: 0 }}>
      {segs.map((s, i) =>
        s.mention ? (
          // biome-ignore lint/suspicious/noArrayIndexKey: 片段顺序固定
          <Typography.Text key={i} type="success">
            {s.text}
          </Typography.Text>
        ) : (
          // biome-ignore lint/suspicious/noArrayIndexKey: 片段顺序固定
          <span key={i}>{s.text}</span>
        ),
      )}
    </Typography.Paragraph>
  )
}

export interface CommentThreadsProps {
  threads: Thread[]
  name: (id: string) => string
  canDelete: (c: CommentItem) => boolean
  onReply?: (c: CommentItem) => void
  onDelete?: (c: CommentItem) => void
}

/** 评论列表视图：正文按纯文本显示，@ 提及高亮。 */
export function CommentThreads({ threads, name, canDelete, onReply, onDelete }: CommentThreadsProps) {
  const { t } = useTranslation()
  if (threads.length === 0) return <EmptyState size="inline" illustration="inbox" title={t('comments.empty')} />
  const item = (c: CommentItem, reply: boolean) => (
    <List.Item
      key={c.id}
      style={reply ? { paddingLeft: tokens.space[8] } : undefined}
      actions={[
        ...(!reply && !c.deleted && onReply
          ? [
              <Button key="r" type="link" size="small" onClick={() => onReply(c)}>
                {t('comments.reply')}
              </Button>,
            ]
          : []),
        ...(!c.deleted && canDelete(c) && onDelete
          ? [
              <ConfirmButton
                key="d"
                type="link"
                size="small"
                danger
                confirm={{ title: t('comments.deleteConfirm') }}
                onConfirm={() => onDelete(c)}
              >
                {t('ops.delete')}
              </ConfirmButton>,
            ]
          : []),
      ]}
    >
      <List.Item.Meta
        title={
          <Space size="small">
            <Typography.Text strong>{name(c.author_id)}</Typography.Text>
            <Typography.Text type="secondary">{c.created_at}</Typography.Text>
            {c.edited_at && <Typography.Text type="secondary">({t('comments.edited')})</Typography.Text>}
          </Space>
        }
        description={<Body c={c} name={name} />}
      />
    </List.Item>
  )
  return (
    <List
      dataSource={threads}
      renderItem={(th) => [item(th.comment, false), ...th.replies.map((r) => item(r, true))]}
    />
  )
}

/** 记录评论（<app>.comment.list / create / delete，P1，第 7.13 节）；@ 提及从组织搜索中选人。 */
export function CommentsPanel({
  app,
  object,
  id,
  meId,
  isAdmin,
}: {
  app: string
  object: string
  id: string
  meId?: string
  isAdmin: boolean
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const name = useUserNames()
  const { busy, run } = useAction()
  const [body, setBody] = useState('')
  const [picked, setPicked] = useState<Array<{ id: string; name: string }>>([])
  const [replyTo, setReplyTo] = useState<CommentItem | null>(null)
  const [search, setSearch] = useState('')
  const key = [app, 'comment.list', object, id]
  const q = useInfiniteQuery({
    queryKey: key,
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      client.call<CommentListOutput>(
        `${app}.comment.list`,
        { object, record_id: id, limit: 50, ...(pageParam ? { cursor: pageParam } : {}) },
        { signal },
      ),
    getNextPageParam: (last) => (last.hasMore !== false && last.nextCursor ? last.nextCursor : undefined),
  })
  const people = useQuery({
    queryKey: ['platform.org.search', search],
    enabled: search.length > 0,
    queryFn: ({ signal }) =>
      client.call<OrgSearchOutput>('platform.org.search', { query: search, limit: 10 }, { signal }),
  })
  const refresh = () => qc.invalidateQueries({ queryKey: key })
  const submit = () =>
    void run(async () => {
      const text = body.trim()
      await client.call(
        `${app}.comment.create`,
        {
          object,
          record_id: id,
          body: text,
          mentions: mentionsIn(text, picked),
          ...(replyTo ? { parent_id: replyTo.id } : {}),
        },
        idem(),
      )
      setBody('')
      setPicked([])
      setReplyTo(null)
      await refresh()
    })
  const items = q.data?.pages.flatMap((p) => p.items) ?? []
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      {/* 出错且没有已加载的数据时只显示错误与重试，不显示空状态（ADR-130） */}
      {q.error && q.data === undefined ? (
        <ErrorState size="inline" error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <CommentThreads
          threads={threadComments(items)}
          name={name}
          canDelete={(c) => isAdmin || c.author_id === meId}
          onReply={setReplyTo}
          onDelete={(c) =>
            void run(async () => {
              await client.call(`${app}.comment.delete`, { id: c.id }, idem())
              await refresh()
            })
          }
        />
      )}
      {q.hasNextPage && (
        <Button size="small" loading={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
          {t('common.loadMore')}
        </Button>
      )}
      {replyTo && (
        <Space>
          <Typography.Text type="secondary">{t('comments.replyTo', { name: name(replyTo.author_id) })}</Typography.Text>
          <Button type="link" size="small" onClick={() => setReplyTo(null)}>
            {t('comments.cancelReply')}
          </Button>
        </Space>
      )}
      <Mentions
        aria-label={t('comments.title')}
        rows={3}
        value={body}
        placeholder={t('comments.placeholder')}
        onChange={setBody}
        onSearch={(s) => setSearch(s.trim())}
        loading={people.isFetching}
        options={(people.data?.users ?? []).map((u) => ({ key: u.id, value: u.displayName, label: u.displayName }))}
        onSelect={(o) => {
          const u = people.data?.users.find((x) => x.displayName === o.value)
          if (u) setPicked((p) => [...p, { id: u.id, name: u.displayName }])
        }}
        status={body.length > MAX ? 'error' : ''}
      />
      {body.length > MAX && <Typography.Text type="danger">{t('comments.tooLong')}</Typography.Text>}
      <Button type="primary" disabled={!body.trim() || body.length > MAX} loading={busy} onClick={submit}>
        {t('comments.send')}
      </Button>
    </Space>
  )
}
