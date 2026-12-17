// 页面历史版本（第 22.3 节）：版本号、编辑者（AI 整理或某位管理员）、说明；查看某版正文并恢复。

import { useQuery, useQueryClient } from '@tanstack/react-query'
import { kbKey, kbPageKey, listKbPageVersions, rollbackKbPage } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, errorText, hairline, px, StatusTag, tokens } from '@zeokeel/ui'
import { App, Button, Drawer, Grid, Modal, Skeleton } from 'antd'
import { useState } from 'react'
import { useDateTime } from '../../../shared/datetime.ts'
import { idem } from '../../../shared/useAction.ts'
import { KbMarkdown } from './KbMarkdown.tsx'

export function KbHistoryDrawer({ kbId, path, onClose }: { kbId: string; path: string; onClose: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const fmt = useDateTime()
  const screens = Grid.useBreakpoint()
  const { message, modal } = App.useApp()
  const [viewing, setViewing] = useState<number>()
  const q = useQuery({
    queryKey: ['platform.kb.page.versions', kbId, path],
    queryFn: ({ signal }) => listKbPageVersions(client, kbId, path, undefined, { signal }),
  })
  const items = q.data?.items ?? []
  const latest = items[0]?.version
  const rollback = (version: number) =>
    modal.confirm({
      title: t('knowledgeBase.history.rollbackConfirm', { version }),
      content: t('knowledgeBase.history.rollbackHint', { version }),
      okText: t('knowledgeBase.history.rollback'),
      okButtonProps: { 'data-action': 'kb-rollback-ok' } as never,
      onOk: async () => {
        try {
          const p = await rollbackKbPage(client, kbId, path, version, idem())
          qc.setQueryData(kbPageKey(kbId, path), p)
          void qc.invalidateQueries({ queryKey: ['platform.kb.page.versions', kbId, path] })
          void qc.invalidateQueries({ queryKey: kbKey(kbId) })
          void message.success(t('knowledgeBase.history.rolledBack', { version }))
          setViewing(undefined)
        } catch (e) {
          void message.error(errorText(t, e))
        }
      },
    })
  return (
    <Drawer open title={t('knowledgeBase.history.title')} width={screens.md ? 460 : '100%'} onClose={onClose}>
      {q.isPending ? (
        <Skeleton active />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : items.length === 0 ? (
        <EmptyState size="inline" title={t('knowledgeBase.history.empty')} />
      ) : (
        <ol data-zk="kb-history" style={{ listStyle: 'none', margin: 0, padding: 0 }}>
          {items.map((v) => (
            <li
              key={v.version}
              data-version={v.version}
              style={{ padding: `${px(tokens.space[3])} 0`, borderBottom: hairline(cssVar('color.split')) }}
            >
              <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], flexWrap: 'wrap' }}>
                <strong>{t('knowledgeBase.browse.version', { version: v.version })}</strong>
                {v.version === latest && <StatusTag tone="success" label={t('knowledgeBase.history.current')} />}
                <StatusTag
                  tone={v.editedBy === 'ai' ? 'neutral' : 'accent'}
                  label={v.editedBy === 'ai' ? t('knowledgeBase.history.ai') : v.editorName || '—'}
                />
                <span
                  style={{ marginLeft: 'auto', fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}
                >
                  {fmt(v.createdAt)}
                </span>
              </div>
              {v.note && (
                <div
                  style={{
                    fontSize: tokens.font.size.xs,
                    color: cssVar('color.textSecondary'),
                    marginTop: tokens.space[1],
                  }}
                >
                  {v.note}
                </div>
              )}
              <div style={{ display: 'flex', gap: tokens.space[2], marginTop: tokens.space[1] }}>
                <Button size="small" type="link" style={{ paddingInline: 0 }} onClick={() => setViewing(v.version)}>
                  {t('knowledgeBase.history.view')}
                </Button>
                {v.version !== latest && (
                  <Button size="small" type="link" data-action="kb-rollback" onClick={() => rollback(v.version)}>
                    {t('knowledgeBase.history.rollback')}
                  </Button>
                )}
              </div>
            </li>
          ))}
        </ol>
      )}
      {viewing !== undefined && (
        <VersionView
          kbId={kbId}
          path={path}
          version={viewing}
          canRollback={viewing !== latest}
          onRollback={() => rollback(viewing)}
          onClose={() => setViewing(undefined)}
        />
      )}
    </Drawer>
  )
}

function VersionView({
  kbId,
  path,
  version,
  canRollback,
  onRollback,
  onClose,
}: {
  kbId: string
  path: string
  version: number
  canRollback: boolean
  onRollback: () => void
  onClose: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const q = useQuery({
    queryKey: ['platform.kb.page.versions', kbId, path, version],
    queryFn: ({ signal }) => listKbPageVersions(client, kbId, path, version, { signal }),
  })
  return (
    <Modal
      open
      width={820}
      title={`${q.data?.version?.title ?? ''} · ${t('knowledgeBase.browse.version', { version })}`}
      onCancel={onClose}
      footer={
        canRollback ? (
          <Button type="primary" onClick={onRollback}>
            {t('knowledgeBase.history.rollback')}
          </Button>
        ) : null
      }
    >
      {q.isPending ? (
        <Skeleton active />
      ) : q.isError ? (
        <ErrorState size="inline" error={q.error} />
      ) : (
        <div style={{ maxHeight: '60vh', overflow: 'auto' }}>
          <KbMarkdown text={q.data.content ?? ''} kbId={kbId} />
        </div>
      )}
    </Modal>
  )
}
