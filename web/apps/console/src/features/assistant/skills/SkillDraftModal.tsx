// 从对话 / 任务记录生成技能草稿（第 21.3.9 节，ADR-337）：多选 ≤5 个对话或 ≤10 个任务 → platform.skill.mine.draft →
// 在编辑器中确认后保存。草稿不落库。

import { useQuery } from '@tanstack/react-query'
import { draftSkill, listAgentTasks, type SkillDraft } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, EmptyState, ErrorState, errorText, tokens, useDateTimeFormat } from '@zeokeel/ui'
import { Alert, Button, Checkbox, Modal, Segmented, Skeleton, Spin, Typography } from 'antd'
import { useEffect, useRef, useState } from 'react'
import { useConversationList } from '../aiworkHooks.ts'

const MAX_CONVERSATIONS = 5
const MAX_TASKS = 10

type Tab = 'conversations' | 'tasks'

export interface SkillDraftPick {
  conversationIds?: string[]
  taskIds?: string[]
}

/** 勾选上限内切换选中。 */
export function togglePick(list: readonly string[], id: string, max: number): string[] {
  if (list.includes(id)) return list.filter((x) => x !== id)
  if (list.length >= max) return [...list]
  return [...list, id]
}

export function SkillDraftModal({
  open,
  initial,
  autoStart = false,
  onClose,
  onDraft,
}: {
  open: boolean
  /** 预选（例如从完成提示进入时的任务）。 */
  initial?: SkillDraftPick | undefined
  /** 打开即生成（预选来自 "存为技能"）。 */
  autoStart?: boolean
  onClose: () => void
  onDraft: (d: SkillDraft, pick: SkillDraftPick) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const fmt = useDateTimeFormat()
  const [tab, setTab] = useState<Tab>(initial?.taskIds?.length ? 'tasks' : 'conversations')
  const [conv, setConv] = useState<string[]>(initial?.conversationIds ?? [])
  const [tasks, setTasks] = useState<string[]>(initial?.taskIds ?? [])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | undefined>()
  const conversations = useConversationList()
  const taskList = useQuery({
    queryKey: ['platform.agent.task.list', 'skill-draft'],
    queryFn: ({ signal }) => listAgentTasks(client, { limit: 30, signal }),
    enabled: open && tab === 'tasks',
  })
  const started = useRef(false)

  const pick: SkillDraftPick = tab === 'conversations' ? { conversationIds: conv } : { taskIds: tasks }
  const count = tab === 'conversations' ? conv.length : tasks.length

  const generate = async (p: SkillDraftPick) => {
    setBusy(true)
    setError(undefined)
    try {
      const d = await draftSkill(client, p)
      onDraft(d, p)
    } catch (e) {
      setError(t('mySkills.draft.failed', { reason: errorText(t, e) }))
    } finally {
      setBusy(false)
    }
  }

  // biome-ignore lint/correctness/useExhaustiveDependencies: 只在打开时按预选初始化
  useEffect(() => {
    if (!open) {
      started.current = false
      return
    }
    setConv(initial?.conversationIds ?? [])
    setTasks(initial?.taskIds ?? [])
    setTab(initial?.taskIds?.length ? 'tasks' : 'conversations')
    setError(undefined)
    if (autoStart && !started.current && (initial?.conversationIds?.length || initial?.taskIds?.length)) {
      started.current = true
      void generate(initial)
    }
  }, [open])

  const row = (id: string, title: string, sub: string, checked: boolean, onToggle: () => void, disabled: boolean) => (
    <div
      key={id}
      data-zk="skill-draft-option"
      style={{
        padding: `${tokens.space[2]}px ${tokens.space[3]}px`,
        borderRadius: tokens.radius.control,
        background: checked ? cssVar('color.primaryBgSubtle') : undefined,
      }}
    >
      <Checkbox checked={checked} disabled={disabled} onChange={onToggle} style={{ width: '100%' }}>
        <span style={{ display: 'flex', flexDirection: 'column', minWidth: 0 }}>
          <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{title}</span>
          <span style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>{sub}</span>
        </span>
      </Checkbox>
    </div>
  )

  const convItems = conversations.data?.items ?? []
  const taskItems = taskList.data?.items ?? []
  const list =
    tab === 'conversations' ? (
      conversations.isError && !conversations.data ? (
        <ErrorState error={conversations.error} onRetry={() => void conversations.refetch()} />
      ) : conversations.isPending ? (
        <Skeleton active paragraph={{ rows: 5 }} />
      ) : convItems.length === 0 ? (
        <EmptyState illustration="inbox" title={t('mySkills.draft.empty')} />
      ) : (
        convItems.map((c) =>
          row(
            c.id,
            c.title || t('mySkills.draft.untitled'),
            fmt.relative(c.updatedAt),
            conv.includes(c.id),
            () => setConv((l) => togglePick(l, c.id, MAX_CONVERSATIONS)),
            !conv.includes(c.id) && conv.length >= MAX_CONVERSATIONS,
          ),
        )
      )
    ) : taskList.isError && !taskList.data ? (
      <ErrorState error={taskList.error} onRetry={() => void taskList.refetch()} />
    ) : taskList.isPending ? (
      <Skeleton active paragraph={{ rows: 5 }} />
    ) : taskItems.length === 0 ? (
      <EmptyState illustration="inbox" title={t('mySkills.draft.emptyTasks')} />
    ) : (
      taskItems.map((k) =>
        row(
          k.id,
          k.goal || t('mySkills.draft.untitled'),
          `${t(`personalAssistant.tasks.state.${k.state}`, { defaultValue: '' })} · ${fmt.relative(k.updatedAt)}`,
          tasks.includes(k.id),
          () => setTasks((l) => togglePick(l, k.id, MAX_TASKS)),
          !tasks.includes(k.id) && tasks.length >= MAX_TASKS,
        ),
      )
    )

  return (
    <Modal
      open={open}
      title={t('mySkills.draft.title')}
      onCancel={busy ? undefined : onClose}
      maskClosable={!busy}
      closable={!busy}
      width={600}
      destroyOnHidden
      data-zk="skill-draft-modal"
      footer={
        <div style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2] }}>
          <Typography.Text type="secondary" style={{ marginInlineEnd: 'auto' }}>
            {t('mySkills.draft.selected', { count })} ·{' '}
            {tab === 'conversations' ? t('mySkills.draft.pickLimitConversations') : t('mySkills.draft.pickLimitTasks')}
          </Typography.Text>
          <Button onClick={onClose} disabled={busy}>
            {t('mySkills.editor.cancel')}
          </Button>
          <Button
            type="primary"
            disabled={count === 0}
            loading={busy}
            onClick={() => void generate(pick)}
            data-action="skill-draft-generate"
          >
            {t('mySkills.draft.generate')}
          </Button>
        </div>
      }
    >
      <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
        <Typography.Paragraph type="secondary" style={{ margin: 0 }}>
          {t('mySkills.draft.intro')}
        </Typography.Paragraph>
        {error && <Alert type="error" showIcon title={error} data-zk="skill-draft-error" />}
        {busy ? (
          <div style={{ padding: tokens.space[6], textAlign: 'center' }} data-zk="skill-draft-busy">
            <Spin />
            <div style={{ marginTop: tokens.space[3], color: cssVar('color.textSecondary') }}>
              {t('mySkills.draft.generating')}
            </div>
          </div>
        ) : (
          <>
            <Segmented<Tab>
              value={tab}
              onChange={setTab}
              options={[
                { value: 'conversations', label: t('mySkills.draft.tabConversations') },
                { value: 'tasks', label: t('mySkills.draft.tabTasks') },
              ]}
              data-zk="skill-draft-tabs"
            />
            <div style={{ maxHeight: 360, overflowY: 'auto', display: 'flex', flexDirection: 'column' }}>{list}</div>
          </>
        )}
      </div>
    </Modal>
  )
}
