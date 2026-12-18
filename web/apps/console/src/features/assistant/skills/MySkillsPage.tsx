// /assistant/skills 与 /me/skills「我的技能」（第 21.3.9 节，ADR-335～338）：本人能用的全部技能——自己创建的个人技能
// 与管理员分发的团队技能，标明来源；状态（启用 / 试用中 / 已停用）、最近成功使用、超过 90 天未成功使用的提示；
// 新建、从对话 / 任务记录生成草稿、编辑、申请分享给团队、删除；团队技能只能为自己停用。

import { ClockCircleOutlined, PlusOutlined, ThunderboltOutlined, WarningOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  deleteMySkill,
  filterMySkills,
  formFromDraft,
  listMySkills,
  MY_SKILLS_KEY,
  type MySkillFilter,
  type MySkillItem,
  type SkillStatus,
  setMySkillStatus,
  shareMySkill,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import {
  cssVar,
  EmptyState,
  ErrorState,
  errorText,
  PageHeader,
  px,
  RowActions,
  StatusTag,
  type StatusTone,
  tokens,
  useDateTimeFormat,
} from '@zeokeel/ui'
import { Alert, App, Button, Card, Segmented, Select, Skeleton, Space, Switch, Typography } from 'antd'
import { useEffect, useState } from 'react'
import { useSearchParams } from 'react-router'
import { idem } from '../../../shared/useAction.ts'
import { ConnectorSkillsSection } from './ConnectorSkills.tsx'
import { SkillDraftModal, type SkillDraftPick } from './SkillDraftModal.tsx'
import { SkillEditorDrawer, type SkillEditorTarget } from './SkillEditor.tsx'
import { ToolSkillsSection } from './ToolSkills.tsx'

const TABS: MySkillFilter[] = ['all', 'mine', 'team']
const STATUS: SkillStatus[] = ['enabled', 'trial', 'disabled']
const statusTone: Record<SkillStatus, StatusTone> = { enabled: 'success', trial: 'warning', disabled: 'neutral' }

function parseTab(v: string | null): MySkillFilter {
  return TABS.includes(v as MySkillFilter) ? (v as MySkillFilter) : 'all'
}

/** 从 URL 取预选：?fromTask=…（完成提示 "存为技能"）、?fromConversation=a,b（对话里 "总结成技能"）。 */
function pickFromParams(p: URLSearchParams): SkillDraftPick | undefined {
  const split = (v: string | null) =>
    (v ?? '')
      .split(',')
      .map((x) => x.trim())
      .filter(Boolean)
  const taskIds = split(p.get('fromTask'))
  const conversationIds = split(p.get('fromConversation'))
  if (taskIds.length) return { taskIds: taskIds.slice(0, 10) }
  if (conversationIds.length) return { conversationIds: conversationIds.slice(0, 5) }
  return undefined
}

function SkillCard({
  item,
  busy,
  onOpen,
  onStatus,
  onShare,
  onDelete,
}: {
  item: MySkillItem
  busy: boolean
  onOpen: () => void
  onStatus: (s: SkillStatus) => void
  onShare: (cancel: boolean) => void
  onDelete: () => void
}) {
  const { t } = useTranslation()
  const fmt = useDateTimeFormat()
  const mine = item.source === 'mine'
  const scope = ['builtin', 'org', 'department'].includes(item.scopeLevel) ? item.scopeLevel : 'other'
  const counts = [
    item.stepCount > 0 ? t('mySkills.steps', { count: item.stepCount }) : '',
    item.noteCount > 0 ? t('mySkills.notes', { count: item.noteCount }) : '',
    item.fileCount > 0 ? t('mySkills.files', { count: item.fileCount }) : '',
  ].filter(Boolean)
  return (
    <div
      data-zk="skill-card"
      data-source={item.source}
      data-status={item.status}
      style={{
        display: 'flex',
        flexDirection: 'column',
        gap: tokens.space[2],
        padding: tokens.space[4],
        border: `solid ${cssVar('color.border')}`,
        borderWidth: 1,
        borderRadius: tokens.radius.card,
        background: cssVar('color.bgContainer'),
        opacity: item.status === 'disabled' ? 0.75 : 1,
        minWidth: 0,
      }}
    >
      <div style={{ display: 'flex', alignItems: 'flex-start', gap: tokens.space[2] }}>
        <button
          type="button"
          onClick={onOpen}
          data-action={mine ? 'skill-edit' : 'skill-view'}
          style={{
            flex: 1,
            minWidth: 0,
            padding: 0,
            border: 0,
            background: 'none',
            font: 'inherit',
            textAlign: 'start',
            cursor: 'pointer',
            color: cssVar('color.text'),
            fontWeight: tokens.font.weight.medium,
            overflowWrap: 'anywhere',
          }}
        >
          {item.title}
        </button>
        <StatusTag tone={mine ? 'accent' : 'neutral'} data-zk="skill-source">
          {mine ? t('mySkills.source.mine') : t(`mySkills.teamScope.${scope}`)}
        </StatusTag>
      </div>
      <Typography.Paragraph
        type="secondary"
        style={{ margin: 0, fontSize: tokens.font.size.base }}
        ellipsis={{ rows: 2, tooltip: item.when }}
      >
        {item.description || item.when}
      </Typography.Paragraph>
      <div
        style={{
          display: 'flex',
          flexWrap: 'wrap',
          gap: `${tokens.space[1]}px ${tokens.space[3]}px`,
          fontSize: tokens.font.size.xs,
          color: cssVar('color.textSecondary'),
        }}
      >
        <span data-zk="skill-last-success">
          <ClockCircleOutlined aria-hidden />{' '}
          {item.lastSuccessAt
            ? t('mySkills.lastSuccess', { time: fmt.relative(item.lastSuccessAt) })
            : t('mySkills.neverUsed')}
        </span>
        {counts.length > 0 && <span>{counts.join(' · ')}</span>}
      </div>
      {item.stale && item.status !== 'disabled' && (
        <div data-zk="skill-stale" style={{ fontSize: tokens.font.size.xs, color: cssVar('color.warning') }}>
          <WarningOutlined aria-hidden /> {t('mySkills.stale')}
        </div>
      )}
      {item.shareRequested && (
        <div>
          <StatusTag tone="processing" data-zk="skill-share-requested">
            {t('mySkills.shareRequested')}
          </StatusTag>
        </div>
      )}
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          gap: tokens.space[2],
          marginTop: 'auto',
          paddingTop: tokens.space[2],
          borderTop: `solid ${cssVar('color.split')}`,
          borderTopWidth: 1,
        }}
      >
        {mine ? (
          <Select<SkillStatus>
            size="small"
            value={item.status}
            disabled={busy}
            onChange={onStatus}
            style={{ width: 112 }}
            aria-label={t('mySkills.statusLabel')}
            data-zk="skill-status"
            labelRender={() => (
              <StatusTag tone={statusTone[item.status]}>{t(`mySkills.status.${item.status}`)}</StatusTag>
            )}
            options={STATUS.map((s) => ({
              value: s,
              label: (
                <span title={t(`mySkills.statusHelp.${s}`)} data-status={s}>
                  {t(`mySkills.status.${s}`)}
                </span>
              ),
            }))}
          />
        ) : (
          <Space size={tokens.space[1]} title={t('mySkills.teamNote')}>
            <Switch
              size="small"
              checked={item.status !== 'disabled'}
              disabled={busy}
              onChange={(on) => onStatus(on ? 'enabled' : 'disabled')}
              data-action="skill-team-toggle"
              aria-label={t('mySkills.statusLabel')}
            />
            <StatusTag tone={statusTone[item.status]}>{t(`mySkills.status.${item.status}`)}</StatusTag>
          </Space>
        )}
        <span style={{ marginInlineStart: 'auto' }}>
          <RowActions
            inline={1}
            actions={[
              {
                key: 'open',
                label: mine ? t('mySkills.edit') : t('mySkills.view'),
                onClick: onOpen,
                action: 'skill-open',
              },
              {
                key: 'share',
                label: item.shareRequested ? t('mySkills.shareCancel') : t('mySkills.share'),
                hidden: !mine,
                disabled: busy,
                onClick: () => onShare(item.shareRequested),
                action: 'skill-share',
              },
              {
                key: 'delete',
                label: t('mySkills.delete'),
                hidden: !mine,
                danger: true,
                disabled: busy,
                confirm: { title: t('mySkills.deleteConfirm', { title: item.title }) },
                onClick: onDelete,
                action: 'skill-delete',
              },
            ]}
          />
        </span>
      </div>
    </div>
  )
}

export function MySkillsPage() {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const [params, setParams] = useSearchParams()
  const tab = parseTab(params.get('tab'))
  const q = useQuery({ queryKey: MY_SKILLS_KEY, queryFn: ({ signal }) => listMySkills(client, { signal }) })
  const [editor, setEditor] = useState<SkillEditorTarget | undefined>()
  const [draft, setDraft] = useState<{ open: boolean; initial?: SkillDraftPick; auto?: boolean }>({ open: false })
  const [busyId, setBusyId] = useState<string | undefined>()

  // 从完成提示 / 对话进入：直接按预选生成草稿
  // biome-ignore lint/correctness/useExhaustiveDependencies: 只在进入时读取一次
  useEffect(() => {
    const pick = pickFromParams(params)
    if (!pick) return
    setDraft({ open: true, initial: pick, auto: true })
    const next = new URLSearchParams(params)
    next.delete('fromTask')
    next.delete('fromConversation')
    setParams(next, { replace: true })
  }, [])

  const items = q.data?.items ?? []
  const shown = filterMySkills(items, tab)
  const limit = q.data?.mineLimit ?? 100
  const full = (q.data?.mineCount ?? 0) >= limit
  const refresh = () => void qc.invalidateQueries({ queryKey: MY_SKILLS_KEY })

  const act = async (id: string, fn: () => Promise<void>) => {
    setBusyId(id)
    try {
      await fn()
    } catch (e) {
      void message.error(errorText(t, e))
    } finally {
      setBusyId(undefined)
      refresh()
    }
  }
  const changeStatus = (item: MySkillItem, s: SkillStatus) =>
    act(item.id, async () => {
      // 乐观更新：开关立即变化
      qc.setQueryData(MY_SKILLS_KEY, (old: typeof q.data) =>
        old ? { ...old, items: old.items.map((x) => (x.id === item.id ? { ...x, status: s } : x)) } : old,
      )
      await setMySkillStatus(client, item.id, s, idem())
      void message.success(
        item.source === 'team'
          ? t(s === 'disabled' ? 'mySkills.teamToggleOff' : 'mySkills.teamToggleOn')
          : t('mySkills.statusChanged', { status: t(`mySkills.status.${s}`) }),
      )
    })
  const share = (item: MySkillItem, cancel: boolean) =>
    act(item.id, async () => {
      await shareMySkill(client, item.id, cancel, idem())
      void message.success(cancel ? t('mySkills.shareCancelled') : t('mySkills.shareDone'))
    })
  const remove = (item: MySkillItem) =>
    act(item.id, async () => {
      await deleteMySkill(client, item.id, idem())
      void message.success(t('mySkills.deleted'))
    })

  const createBtn = (primary: boolean) => (
    <Button
      type={primary ? 'primary' : 'default'}
      icon={<PlusOutlined />}
      disabled={full}
      onClick={() => setEditor({ mode: 'create' })}
      data-action="skill-create"
    >
      {t('mySkills.create')}
    </Button>
  )
  const fromChatBtn = (primary: boolean) => (
    <Button
      type={primary ? 'primary' : 'default'}
      icon={<ThunderboltOutlined />}
      disabled={full}
      onClick={() => setDraft({ open: true })}
      data-action="skill-from-chat"
    >
      {t('mySkills.fromChat')}
    </Button>
  )

  return (
    <div data-zk="my-skills-page" style={{ display: 'flex', flexDirection: 'column', gap: tokens.layout.cardGap }}>
      <PageHeader
        title={t('mySkills.title')}
        description={t('mySkills.intro')}
        actions={
          <Space wrap>
            {fromChatBtn(false)}
            {createBtn(true)}
          </Space>
        }
      />
      {full && <Alert type="warning" showIcon title={t('mySkills.limitReached', { limit })} data-zk="skill-limit" />}
      <Card>
        {q.isError && q.data === undefined ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : q.isPending ? (
          <Skeleton active paragraph={{ rows: 5 }} />
        ) : items.length === 0 ? (
          <EmptyState
            illustration="inbox"
            title={t('mySkills.emptyTitle')}
            description={t('mySkills.emptyHint')}
            action={fromChatBtn(true)}
            secondary={createBtn(false)}
          />
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[3], flexWrap: 'wrap' }}>
              <Segmented<MySkillFilter>
                value={tab}
                onChange={(v) => {
                  const next = new URLSearchParams(params)
                  if (v === 'all') next.delete('tab')
                  else next.set('tab', v)
                  setParams(next, { replace: true })
                }}
                options={TABS.map((k) => ({ value: k, label: t(`mySkills.filter.${k}`) }))}
                data-zk="skill-filter"
              />
              <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }} data-zk="skill-mine-count">
                {t('mySkills.mineCount', { count: q.data?.mineCount ?? 0, limit })}
              </Typography.Text>
            </div>
            {shown.length === 0 ? (
              <EmptyState
                illustration="inbox"
                title={tab === 'team' ? t('mySkills.emptyFilterTeam') : t('mySkills.emptyFilterMine')}
              />
            ) : (
              <div
                data-zk="skill-cards"
                style={{
                  display: 'grid',
                  gridTemplateColumns: `repeat(auto-fill, minmax(${px(280)}, 1fr))`,
                  gap: tokens.space[3],
                }}
              >
                {shown.map((item) => (
                  <SkillCard
                    key={item.id}
                    item={item}
                    busy={busyId === item.id}
                    onOpen={() => setEditor({ mode: item.source === 'mine' ? 'edit' : 'view', id: item.id })}
                    onStatus={(s) => void changeStatus(item, s)}
                    onShare={(cancel) => void share(item, cancel)}
                    onDelete={() => void remove(item)}
                  />
                ))}
              </div>
            )}
          </div>
        )}
      </Card>
      {/* 随连接器提供的技能（只读，ADR-419） */}
      <ConnectorSkillsSection />
      <ToolSkillsSection />
      <SkillEditorDrawer target={editor} onClose={() => setEditor(undefined)} onSaved={() => setEditor(undefined)} />
      <SkillDraftModal
        open={draft.open}
        initial={draft.initial}
        autoStart={draft.auto ?? false}
        onClose={() => setDraft({ open: false })}
        onDraft={(d, pick) => {
          setDraft({ open: false })
          setEditor({
            mode: 'draft',
            form: formFromDraft(d),
            generated: d.generated,
            ...(d.sourceConversationIds?.length || pick.conversationIds?.length
              ? {
                  conversationIds: d.sourceConversationIds?.length
                    ? d.sourceConversationIds
                    : (pick.conversationIds ?? []),
                }
              : {}),
            ...(d.sourceTaskIds?.length || pick.taskIds?.length
              ? { taskIds: d.sourceTaskIds?.length ? d.sourceTaskIds : (pick.taskIds ?? []) }
              : {}),
          })
        }}
      />
    </div>
  )
}
