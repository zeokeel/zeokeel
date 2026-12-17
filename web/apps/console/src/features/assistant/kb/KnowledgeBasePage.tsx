// /assistant/knowledge/:kbId 一个知识库（第 22 章，ADR-355～358）：
// - 员工（只读）：目录树 + 页面 + 搜索 + 来源资料；手机上目录收进抽屉；
// - 知识库管理员：另外有「资料」「整理记录」「设置与授权」，页面可新建、编辑、看历史版本与恢复、删除；
//   导入资料后 AI 自动整理，进行中时顶部显示进度。

import { ArrowLeftOutlined, CloudUploadOutlined, SyncOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  getKnowledgeBase,
  KB_LIST_KEY,
  type KbDetail,
  kbKey,
  listKnowledgeBases,
  startKbCompile,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, errorText, PageHeader, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, App, Button, Skeleton, Tabs } from 'antd'
import { useState } from 'react'
import { Link, useParams, useSearchParams } from 'react-router'
import { idem } from '../../../shared/useAction.ts'
import { GapsPanel } from '../../bots/BotParts.tsx'
import { KbBrowse } from './KbBrowse.tsx'
import { KbCompilesTab } from './KbCompilesTab.tsx'
import { KbImportModal } from './KbImportModal.tsx'
import { KbSettingsTab } from './KbSettingsTab.tsx'
import { KbSourcesTab } from './KbSourcesTab.tsx'
import { kbHumanText } from './kbLogic.ts'

type Tab = 'pages' | 'sources' | 'compiles' | 'settings' | 'gaps'

export function KnowledgeBasePage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const { kbId = '' } = useParams()
  const [params, setParams] = useSearchParams()
  const tab = (params.get('tab') as Tab | null) ?? 'pages'
  const [importing, setImporting] = useState(false)
  const q = useQuery({
    queryKey: kbKey(kbId),
    queryFn: ({ signal }) => getKnowledgeBase(client, kbId, { signal }),
    // 整理进行中时轮询，完成后页面目录自动更新
    refetchInterval: (query) => {
      const s = (query.state.data as KbDetail | undefined)?.lastCompile?.status
      return s === 'queued' || s === 'running' ? 3000 : false
    },
  })
  const list = useQuery({ queryKey: KB_LIST_KEY, queryFn: ({ signal }) => listKnowledgeBases(client, { signal }) })
  const platformAdmin = list.data?.canCreate === true
  const setTab = (k: Tab) => {
    const next = new URLSearchParams(params)
    if (k === 'pages') next.delete('tab')
    else next.set('tab', k)
    setParams(next)
  }
  const back = (
    <Link
      to="/assistant/knowledge"
      data-action="kb-back"
      style={{ display: 'inline-flex', gap: tokens.space[1], alignItems: 'center' }}
    >
      <ArrowLeftOutlined aria-hidden /> {t('knowledgeBase.back')}
    </Link>
  )
  if (q.isPending) return <Skeleton active />
  if (q.isError)
    return (
      <div data-zk="kb-page">
        <div style={{ marginBottom: tokens.space[4] }}>{back}</div>
        {(q.error as { code?: string }).code === 'not_found' ? (
          <EmptyState
            illustration="search"
            title={t('knowledgeBase.notFound')}
            description={t('knowledgeBase.notFoundHint')}
          />
        ) : (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        )}
      </div>
    )
  const d = q.data
  const admin = d.kb.role === 'admin'
  return (
    <div data-zk="kb-page" data-role={d.kb.role}>
      <div style={{ marginBottom: tokens.space[2], fontSize: tokens.font.size.xs }}>{back}</div>
      <PageHeader
        title={d.kb.name}
        description={d.kb.description || undefined}
        tags={admin ? <StatusTag tone="accent" label={t('knowledgeBase.roleAdmin')} /> : undefined}
        actions={admin ? <AdminActions detail={d} onImport={() => setImporting(true)} /> : undefined}
      />
      {admin && <CompileBanner detail={d} onOpen={() => setTab('compiles')} />}
      {admin ? (
        <Tabs
          activeKey={tab}
          onChange={(k) => setTab(k as Tab)}
          items={[
            {
              key: 'pages',
              label: t('knowledgeBase.tabs.pages'),
              children: <KbBrowse detail={d} onImport={() => setImporting(true)} />,
            },
            {
              key: 'sources',
              label: t('knowledgeBase.tabs.sources'),
              children: <KbSourcesTab kbId={kbId} onImport={() => setImporting(true)} />,
            },
            { key: 'compiles', label: t('knowledgeBase.tabs.compiles'), children: <KbCompilesTab kbId={kbId} /> },
            // 绑定了企业机器人时：机器人没答上来的问题，库管理员可补进本库（ADR-396）
            ...((d.bots?.length ?? 0) > 0
              ? [
                  {
                    key: 'gaps',
                    label: t('kbBots.tab'),
                    children: <GapsPanel scope={{ kbId }} kbs={[{ id: kbId, name: d.kb.name }]} />,
                  },
                ]
              : []),
            {
              key: 'settings',
              label: t('knowledgeBase.tabs.settings'),
              children: <KbSettingsTab detail={d} platformAdmin={platformAdmin} />,
            },
          ]}
        />
      ) : (
        <KbBrowse detail={d} />
      )}
      {importing && <KbImportModal kbId={kbId} onClose={() => setImporting(false)} />}
    </div>
  )
}

function AdminActions({ detail, onImport }: { detail: KbDetail; onImport: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message, modal } = App.useApp()
  const running = detail.lastCompile?.status === 'queued' || detail.lastCompile?.status === 'running'
  const rebuild = () =>
    modal.confirm({
      title: t('knowledgeBase.compileRun.rebuildConfirm'),
      content: t('knowledgeBase.compileRun.rebuildHint'),
      okText: t('knowledgeBase.compileRun.rebuild'),
      okButtonProps: { 'data-action': 'kb-rebuild-ok' } as never,
      onOk: async () => {
        try {
          await startKbCompile(client, detail.kb.id, 'rebuild', idem())
          void message.success(t('knowledgeBase.compileRun.started'))
          void qc.invalidateQueries({ queryKey: kbKey(detail.kb.id) })
          void qc.invalidateQueries({ queryKey: ['platform.kb.compile.list', detail.kb.id] })
        } catch (e) {
          void message.error(errorText(t, e))
        }
      },
    })
  return (
    <div style={{ display: 'flex', gap: tokens.space[2], flexWrap: 'wrap' }}>
      <Button
        icon={<SyncOutlined spin={running} />}
        data-action="kb-rebuild"
        disabled={detail.kb.sources === 0}
        onClick={rebuild}
      >
        {t('knowledgeBase.compileRun.rebuild')}
      </Button>
      <Button type="primary" icon={<CloudUploadOutlined />} data-action="kb-import" onClick={onImport}>
        {t('knowledgeBase.source.import')}
      </Button>
    </div>
  )
}

/** 整理进行中 / 失败时的横幅（完成时不打扰）。 */
function CompileBanner({ detail, onOpen }: { detail: KbDetail; onOpen: () => void }) {
  const { t } = useTranslation()
  const c = detail.lastCompile
  if (!c || c.status === 'done') return null
  const last = c.log?.at(-1)?.text
  if (c.status === 'failed')
    return (
      <Alert
        type="error"
        showIcon
        data-zk="kb-compile-failed"
        style={{ marginBottom: tokens.space[4] }}
        message={t('knowledgeBase.compile.failed')}
        description={
          <>
            {c.error}
            <div style={{ color: cssVar('color.textTertiary') }}>{t('knowledgeBase.compileRun.failedHint')}</div>
          </>
        }
        action={
          <Button size="small" onClick={onOpen}>
            {t('knowledgeBase.tabs.compiles')}
          </Button>
        }
      />
    )
  return (
    <Alert
      type="info"
      showIcon
      icon={<SyncOutlined spin />}
      data-zk="kb-compile-running"
      style={{ marginBottom: tokens.space[4] }}
      // 图标已表示进行中，文字只说一次 "正在整理：<当前步骤>"（U11，ADR-370）
      message={
        <span data-state={c.status}>
          {c.status === 'queued'
            ? t('knowledgeBase.compile.queued')
            : last
              ? t('knowledgeBase.compileRun.progress', { text: kbHumanText(last) })
              : t('knowledgeBase.compileRun.started')}
        </span>
      }
      action={
        <Button size="small" type="link" onClick={onOpen}>
          {t('knowledgeBase.tabs.compiles')}
        </Button>
      }
    />
  )
}
