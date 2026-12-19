import { DeleteOutlined, EditOutlined, EllipsisOutlined, PlusOutlined } from '@ant-design/icons'
import { useQueryClient } from '@tanstack/react-query'
import {
  type AssistantConversationItem,
  conversationDayGroups,
  deleteAssistantConversation,
  renameAssistantConversation,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, ErrorState, errorText, px, tokens } from '@zeokeel/ui'
import { App, Button, Dropdown, Input, Modal, Skeleton, Typography } from 'antd'
import { useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { idem } from '../../shared/useAction.ts'
import { SidebarPrimary } from '../../shell/ShellChrome.tsx'
import { useConversationList } from './aiworkHooks.ts'
import { RailApps } from './RailApps.tsx'
import { RailNav } from './RailNav.tsx'
import { RailTools } from './RailTools.tsx'
import { CONVERSATION_LIST_KEY } from './useAssistantThread.ts'
import { activeTaskIdsOf } from './workbench.ts'
import './aiwork.css'

/** 对话区的最小高度（约 3 行）。 */
const HISTORY_MIN = 120
const RUNNING = new Set(['queued', 'running'])
const WAITING = new Set(['waiting_approval', 'waiting_user', 'blocked'])

/**
 * 左侧栏（ADR-220、287、351；r8rail 重排，ADR-424）：整行 "新对话"（搜索对话在侧栏顶部的全局搜索里）→ 两行小图标（待办、任务、定时、文件；
 * 技能、连接器、知识库、记忆）→ "应用（N）" 一行（点开九宫格）→ 按 今天 / 昨天 / 更早 分组的对话列表（占剩余高度、
 * 独立滚动；悬停或当前项右侧一个 "⋯" 菜单：重命名、删除；未结束的任务用标题前的小圆点表示）→ 底部（浏览器状态、
 * 助理身份与设置）。宽屏为常驻侧栏，窄屏为抽屉，内容相同。
 */
export function HistoryRail({ activeId, onNavigate }: { activeId: string | undefined; onNavigate?: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { message, modal } = App.useApp()
  const list = useConversationList()
  const [renaming, setRenaming] = useState<AssistantConversationItem | undefined>()
  const [title, setTitle] = useState('')
  const [blockedBy, setBlockedBy] = useState<string[] | undefined>()
  const items = list.data?.items ?? []
  const groups = conversationDayGroups(items, new Date())

  const rename = async () => {
    if (!renaming || title.trim() === '') return
    try {
      await renameAssistantConversation(client, renaming.id, title.trim(), idem())
      void message.success(t('assistantWorkbench.renameDone'))
      setRenaming(undefined)
      void qc.invalidateQueries({ queryKey: CONVERSATION_LIST_KEY })
    } catch (e) {
      void message.error(errorText(t, e))
    }
  }
  const remove = async (c: AssistantConversationItem) => {
    try {
      await deleteAssistantConversation(client, c.id, idem())
      void message.success(t('assistantWorkbench.deleted'))
      void qc.invalidateQueries({ queryKey: CONVERSATION_LIST_KEY })
      if (c.id === activeId) navigate('/assistant', { replace: true })
    } catch (e) {
      const ids = activeTaskIdsOf(e)
      if (ids && ids.length > 0) setBlockedBy(ids)
      else void message.error(errorText(t, e))
    }
  }

  return (
    <nav
      data-zk="assistant-left"
      aria-label={t('aiShell.rail.label')}
      style={{ display: 'flex', flexDirection: 'column', flex: 1, minHeight: 0, overflowY: 'auto' }}
    >
      <SidebarPrimary>
        {/* 整行 "新对话"；搜索对话并入侧栏顶部的全局搜索（"对话" 一组，ADR-424） */}
        <Button
          icon={<PlusOutlined />}
          block
          data-action="assistant-new-conversation"
          onClick={() => {
            onNavigate?.()
            navigate('/assistant')
          }}
        >
          {t('assistantWorkbench.newChat')}
        </Button>
      </SidebarPrimary>
      <RailNav onNavigate={onNavigate} />
      <RailApps onNavigate={onNavigate} />
      <h2 className="zk-ai-rail-heading zk-ai-rail-heading-static">{t('assistantWorkbench.conversations')}</h2>
      <div
        style={{
          flex: 1,
          // 矮屏时对话区至少留出几行，侧栏整体滚动（ADR-287）
          minHeight: HISTORY_MIN,
          overflowY: 'auto',
          padding: `0 ${px(tokens.space[3])} ${px(tokens.space[3])}`,
          display: 'flex',
          flexDirection: 'column',
          gap: tokens.space[4],
        }}
      >
        {list.isPending ? (
          <Skeleton active paragraph={{ rows: 4 }} title={false} />
        ) : list.isError ? (
          <ErrorState size="compact" error={list.error} onRetry={() => void list.refetch()} />
        ) : items.length === 0 ? (
          <Typography.Text
            type="secondary"
            style={{ fontSize: tokens.font.size.xs, padding: `0 ${px(tokens.space[2])}` }}
          >
            {t('assistantWorkbench.conversationsEmpty')}
          </Typography.Text>
        ) : (
          <div
            data-zk="assistant-conversation-list"
            style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}
          >
            {groups.map((g) => (
              <section
                key={g.key}
                data-zk="ai-history-group"
                data-group={g.key}
                style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}
              >
                <h2
                  style={{
                    margin: 0,
                    padding: `0 ${px(tokens.space[2])} ${px(tokens.space[1])}`,
                    fontSize: tokens.font.size.xs,
                    lineHeight: px(tokens.font.lineHeight.xs),
                    fontWeight: tokens.font.weight.medium,
                    color: cssVar('color.textTertiary'),
                  }}
                >
                  {t(`assistantWorkbench.aiwork.history.${g.key}`)}
                </h2>
                {g.items.map((c) => {
                  const active = c.id === activeId
                  const state = c.lastTask?.state ?? ''
                  const live = RUNNING.has(state) ? 'running' : WAITING.has(state) ? 'waiting' : undefined
                  return (
                    <div
                      key={c.id}
                      className="zk-ai-row-wrap"
                      data-active={active ? 'true' : 'false'}
                      data-zk="assistant-conversation-item"
                    >
                      <Link
                        to={`/assistant/c/${encodeURIComponent(c.id)}`}
                        className="zk-ai-row"
                        data-zk="assistant-conversation-row"
                        data-id={c.id}
                        aria-current={active ? 'page' : undefined}
                        onClick={onNavigate}
                        title={c.title || t('assistantWorkbench.untitled')}
                      >
                        {live && (
                          <span
                            className="zk-ai-live"
                            data-zk="task-state"
                            data-state={state}
                            data-live={live}
                            role="img"
                            aria-label={t(`personalAssistant.tasks.state.${state}`)}
                            title={t(`personalAssistant.tasks.state.${state}`)}
                          />
                        )}
                        <span className="zk-ai-ellipsis">{c.title || t('assistantWorkbench.untitled')}</span>
                      </Link>
                      <span className="zk-ai-row-actions">
                        <Dropdown
                          trigger={['click']}
                          placement="bottomRight"
                          menu={{
                            items: [
                              {
                                key: 'rename',
                                icon: <EditOutlined />,
                                label: <span data-action="assistant-rename">{t('assistantWorkbench.rename')}</span>,
                              },
                              {
                                key: 'delete',
                                danger: true,
                                icon: <DeleteOutlined />,
                                label: (
                                  <span data-action="assistant-delete-conversation">
                                    {t('assistantWorkbench.deleteConversation')}
                                  </span>
                                ),
                              },
                            ],
                            onClick: ({ key }) => {
                              if (key === 'rename') {
                                setRenaming(c)
                                setTitle(c.title)
                              } else {
                                modal.confirm({
                                  title: t('assistantWorkbench.deleteConfirm'),
                                  content: t('assistantWorkbench.deleteConfirmDesc'),
                                  okText: t('assistantWorkbench.deleteConversation'),
                                  okButtonProps: { danger: true },
                                  onOk: () => remove(c),
                                })
                              }
                            },
                          }}
                        >
                          <Button
                            type="text"
                            size="small"
                            icon={<EllipsisOutlined />}
                            aria-label={t('aiShell.rail.more')}
                            title={t('aiShell.rail.more')}
                            data-action="assistant-conversation-more"
                            className="zk-ai-row-more"
                          />
                        </Dropdown>
                      </span>
                    </div>
                  )
                })}
              </section>
            ))}
          </div>
        )}
      </div>
      <RailTools onNavigate={onNavigate} />
      <Modal
        open={blockedBy !== undefined}
        title={t('assistantWorkbench.deleteConversation')}
        onCancel={() => setBlockedBy(undefined)}
        footer={<Button onClick={() => setBlockedBy(undefined)}>{t('assistantWorkbench.files.close')}</Button>}
        destroyOnHidden
      >
        <div
          data-zk="assistant-delete-blocked"
          style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}
        >
          <span>{t('assistantWorkbench.deleteBlocked')}</span>
          {(blockedBy ?? []).map((id, i) => (
            <Link key={id} to={`/assistant/tasks/${encodeURIComponent(id)}`} onClick={() => setBlockedBy(undefined)}>
              {t('assistantWorkbench.deleteBlockedTask')} {i + 1}
            </Link>
          ))}
        </div>
      </Modal>
      <Modal
        open={renaming !== undefined}
        title={t('assistantWorkbench.renameTitle')}
        onCancel={() => setRenaming(undefined)}
        onOk={() => void rename()}
        okText={t('common.save')}
        destroyOnHidden
      >
        <Input
          value={title}
          maxLength={80}
          onChange={(e) => setTitle(e.target.value)}
          onPressEnter={() => void rename()}
        />
      </Modal>
    </nav>
  )
}
