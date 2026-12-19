// 移动端详情的附件与评论区块（ADR-117，第 12.6 节、第 7.13 节、第 13.1.4 节）。

import { useInfiniteQuery, useQueries, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  type CommentItem,
  type CommentListOutput,
  commentSegments,
  mentionsIn,
  type OrgSearchOutput,
  threadComments,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import {
  downloadFile,
  type FieldMeta,
  type FileGetOutput,
  fileIdsOf,
  formatAt,
  previewKind,
  previewUrl,
  useApiClient,
  useFormatOptions as useFormat,
  useUserNames,
} from '@zeokeel/renderer'
import { errorText, formatFileSize, tokens } from '@zeokeel/ui'
import { Button, Dialog, ImageViewer, List, Popup, SearchBar, TextArea, Toast } from 'antd-mobile'
import { useState } from 'react'
import { idem } from '../client.ts'

const MAX = 10000

/** 附件区块：逐个显示名称与大小；图片点开预览，其他文件下载（令牌只有 60 秒，每次操作重新取）。 */
export function FilesSection({
  app,
  fields,
  record,
  title,
}: {
  app: string
  fields: FieldMeta[]
  record: Record<string, unknown>
  title: string
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const files = fields.flatMap((f) => fileIdsOf(record[f.name]).map((id) => ({ field: f, id })))
  const metas = useQueries({
    queries: files.map((f) => ({
      queryKey: [app, 'file.get', f.id],
      staleTime: 50_000,
      queryFn: () => client.call<FileGetOutput>(`${app}.file.get`, { fileId: f.id }),
    })),
  })
  const open = async (id: string, mime: string | undefined) => {
    try {
      if (mime && previewKind(mime) === 'image') {
        const f = await client.call<FileGetOutput>(`${app}.file.get`, { fileId: id })
        ImageViewer.show({ image: previewUrl(f.downloadUrl, f.downloadToken) })
      } else await downloadFile(client, app, id)
    } catch (e) {
      Toast.show({ icon: 'fail', content: errorText(t, e) })
    }
  }
  return (
    <List header={title} mode="card" data-section="files">
      {files.length === 0 && (
        <List.Item>
          <span className="m-hint">{t('recordOps.files.none')}</span>
        </List.Item>
      )}
      {files.map(({ field, id }, i) => {
        const meta = metas[i]?.data
        return (
          <List.Item
            key={`${field.name}/${id}`}
            data-file={id}
            description={[field.title, meta ? formatFileSize(meta.size, { style: 'fixed' }) : '']
              .filter(Boolean)
              .join(' · ')}
            extra={
              <span className="m-hint">
                {meta && previewKind(meta.mime) === 'image'
                  ? t('recordOps.files.preview')
                  : t('recordOps.files.download')}
              </span>
            }
            onClick={() => void open(id, meta?.mime)}
          >
            {meta?.name ?? id}
          </List.Item>
        )
      })}
    </List>
  )
}

/** 评论区块：列表、一层回复、@ 提及同事、作者或应用管理员可删除（<app>.comment.*）。 */
export function CommentsSection({
  app,
  object,
  id,
  meId,
  isAdmin,
  title,
}: {
  app: string
  object: string
  id: string
  meId: string | undefined
  isAdmin: boolean
  title: string
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const fmt = useFormat()
  const [body, setBody] = useState('')
  const [picked, setPicked] = useState<Array<{ id: string; name: string }>>([])
  const [replyTo, setReplyTo] = useState<CommentItem | null>(null)
  const [mentioning, setMentioning] = useState(false)
  const [busy, setBusy] = useState(false)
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
  const items = q.data?.pages.flatMap((p) => p.items) ?? []
  const name = useUserNames(items.flatMap((c) => [c.author_id, ...(c.mentions ?? [])]))
  const threads = threadComments(items)
  const refresh = () => qc.invalidateQueries({ queryKey: key })
  const text = body.trim()
  const tooLong = text.length > MAX

  const submit = async () => {
    if (!text || tooLong) return
    setBusy(true)
    try {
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
    } catch (e) {
      Toast.show({ icon: 'fail', content: errorText(t, e) })
    } finally {
      setBusy(false)
    }
  }

  const remove = async (c: CommentItem) => {
    const ok = await Dialog.confirm({
      content: t('recordOps.comments.deleteConfirm'),
      confirmText: <span style={{ color: 'var(--adm-color-danger)' }}>{t('recordOps.delete')}</span>,
      cancelText: t('common.cancel'),
    })
    if (!ok) return
    try {
      await client.call(`${app}.comment.delete`, { id: c.id }, idem())
      await refresh()
    } catch (e) {
      Toast.show({ icon: 'fail', content: errorText(t, e) })
    }
  }

  const item = (c: CommentItem, reply: boolean) => {
    const canDelete = !c.deleted && (c.author_id === meId || isAdmin)
    const segs = c.deleted
      ? []
      : commentSegments(
          c.body,
          (c.mentions ?? []).map((u) => name(u)),
        )
    return (
      <List.Item
        key={c.id}
        data-comment={c.id}
        style={reply ? { paddingLeft: tokens.space[6] } : undefined}
        description={
          <div>
            {c.deleted ? (
              <span className="m-hint">{t('recordOps.comments.deleted')}</span>
            ) : (
              <div className="m-comment-body">
                {segs.map((s, i) =>
                  s.mention ? (
                    // biome-ignore lint/suspicious/noArrayIndexKey: 片段顺序固定
                    <span key={i} className="m-mention">
                      {s.text}
                    </span>
                  ) : (
                    // biome-ignore lint/suspicious/noArrayIndexKey: 片段顺序固定
                    <span key={i}>{s.text}</span>
                  ),
                )}
              </div>
            )}
            <div className="m-comment-meta">
              <span>{formatAt(c.created_at, fmt)}</span>
              {c.edited_at && <span>（{t('recordOps.comments.edited')}）</span>}
              {!reply && !c.deleted && (
                <button type="button" className="m-text-button" onClick={() => setReplyTo(c)}>
                  {t('recordOps.comments.reply')}
                </button>
              )}
              {canDelete && (
                <button
                  type="button"
                  className="m-text-button"
                  data-action="comment-delete"
                  onClick={() => void remove(c)}
                >
                  {t('recordOps.delete')}
                </button>
              )}
            </div>
          </div>
        }
      >
        {name(c.author_id)}
      </List.Item>
    )
  }

  return (
    <List header={title} mode="card" data-section="comments">
      {q.error && <List.Item>{errorText(t, q.error)}</List.Item>}
      {q.isSuccess && threads.length === 0 && (
        <List.Item>
          <span className="m-hint">{t('recordOps.comments.empty')}</span>
        </List.Item>
      )}
      {threads.flatMap((th) => [item(th.comment, false), ...th.replies.map((r) => item(r, true))])}
      {q.hasNextPage && (
        <List.Item onClick={() => void q.fetchNextPage()}>
          <span className="m-hint">{t('common.loadMore')}</span>
        </List.Item>
      )}
      <List.Item>
        {replyTo && (
          <div className="m-comment-reply">
            <span>{t('recordOps.comments.replyTo', { name: name(replyTo.author_id) })}</span>
            <button type="button" className="m-text-button" onClick={() => setReplyTo(null)}>
              {t('recordOps.comments.cancelReply')}
            </button>
          </div>
        )}
        <TextArea
          aria-label={t('recordOps.comments.title')}
          data-comment-input
          placeholder={t('recordOps.comments.placeholder')}
          value={body}
          onChange={setBody}
          autoSize={{ minRows: 2, maxRows: 6 }}
        />
        {tooLong && <div className="m-error">{t('recordOps.comments.tooLong')}</div>}
        <div className="m-row m-comment-actions">
          <Button size="small" data-action="comment-mention" onClick={() => setMentioning(true)}>
            {t('recordOps.comments.mention')}
          </Button>
          <Button
            size="small"
            color="primary"
            data-action="comment-send"
            disabled={!text || tooLong}
            loading={busy}
            onClick={() => void submit()}
          >
            {t('recordOps.comments.send')}
          </Button>
        </div>
      </List.Item>
      {mentioning && (
        <MentionPopup
          onClose={() => setMentioning(false)}
          onPick={(u) => {
            setPicked((p) => [...p, u])
            setBody((b) => `${b}${b && !b.endsWith(' ') ? ' ' : ''}@${u.name} `)
            setMentioning(false)
          }}
        />
      )}
    </List>
  )
}

/** 选择要 @ 的同事（platform.org.search）。 */
function MentionPopup({ onClose, onPick }: { onClose: () => void; onPick: (u: { id: string; name: string }) => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const [query, setQuery] = useState('')
  const people = useQuery({
    queryKey: ['platform.org.search', query],
    enabled: query.trim().length > 0,
    queryFn: ({ signal }) =>
      client.call<OrgSearchOutput>('platform.org.search', { query: query.trim(), limit: 20 }, { signal }),
  })
  return (
    <Popup visible onMaskClick={onClose} bodyStyle={{ height: '70vh' }} destroyOnClose>
      <div className="m-picker">
        <SearchBar placeholder={t('ui.search')} onChange={setQuery} />
        <div className="m-picker-list">
          <List>
            {(people.data?.users ?? []).map((u) => (
              <List.Item key={u.id} data-mention-user={u.id} onClick={() => onPick({ id: u.id, name: u.displayName })}>
                {u.displayName}
              </List.Item>
            ))}
          </List>
        </div>
      </div>
    </Popup>
  )
}
