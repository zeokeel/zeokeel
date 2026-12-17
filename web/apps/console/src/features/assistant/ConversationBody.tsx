// 有消息时才需要的对话部分（首屏预算，ADR-440）：消息流（ThreadView 及其卡片、嵌入表单）与 "本对话" 抽屉内容。
// AI 首页（空对话）不加载本模块；PersonalAssistantPage 经 lazy(() => import('./ConversationBody.tsx')) 按需引用。

import { FolderOpenOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, px, tokens } from '@zeokeel/ui'
import { Button } from 'antd'
import { type ReactNode, useState } from 'react'
import { CommandRuleSection } from './CommandRulePanel.tsx'
import { ContextFileCard } from './ContextFileCard.tsx'
import { MessageActionsHost } from './MessageActions.tsx'
import type { ContextData } from './PersonalAssistantPage.tsx'
import { TargetLink, ThinkingRow, ThreadEntries, useFileActions } from './ThreadView.tsx'
import type { AssistantThread } from './useAssistantThread.ts'
import { WorkspaceBrowser } from './WorkspaceBrowser.tsx'
import { WorkspaceUsageView } from './WorkspaceUsageCard.tsx'

/** 消息流：每条消息的操作（复制、重发……）+ 消息 + 思考中。 */
export function ConversationEntries({
  conversationId,
  thread,
}: {
  conversationId: string | undefined
  thread: AssistantThread
}) {
  return (
    <>
      <MessageActionsHost
        conversationId={conversationId}
        chat={thread.chat}
        resend={thread.resend}
        send={(text) => void thread.send(text)}
      >
        {(messageActions) => (
          <ThreadEntries
            chat={thread.chat}
            onAnswered={thread.answered}
            onRetry={(goal) => void thread.send(goal)}
            messageActions={messageActions}
          />
        )}
      </MessageActionsHost>
      <ThinkingRow chat={thread.chat} />
    </>
  )
}

function SectionLabel({ children }: { children: ReactNode }) {
  return (
    <div
      style={{
        fontSize: tokens.font.size.xs,
        fontWeight: tokens.font.weight.medium,
        color: cssVar('color.textTertiary'),
        padding: `0 ${px(tokens.space[2])}`,
      }}
    >
      {children}
    </div>
  )
}

/** "本对话" 抽屉（ADR-425）：产出的文件 / 涉及的记录 / 命令许可 / 空间将满（只针对当前对话，按需出现）。 */
export function ContextPanel({ data, onNavigate }: { data: ContextData; onNavigate?: () => void }) {
  const { t } = useTranslation()
  const { files, refs, usage, commandRule, conversationId, changes } = data
  const actions = useFileActions(changes)
  const [browse, setBrowse] = useState(false)
  return (
    <aside data-zk="assistant-context" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[5] }}>
      {files.items.length > 0 && (
        <section
          style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}
          data-zk="assistant-context-files"
        >
          <SectionLabel>{t('assistantWorkbench.panel.files')}</SectionLabel>
          {files.items.map((f) => (
            <ContextFileCard key={f.path} file={f} actions={actions} canRead={files.canRead} />
          ))}
          {/* 对话旁的工作区目录树（ADR-348） */}
          {files.canRead && (
            <Button
              type="link"
              size="small"
              icon={<FolderOpenOutlined />}
              data-action="assistant-browse-workspace"
              onClick={() => setBrowse(true)}
              style={{ alignSelf: 'flex-start', paddingInline: 0 }}
            >
              {t('filePreview.browseWorkspace')}
            </Button>
          )}
        </section>
      )}
      <WorkspaceBrowser
        open={browse}
        onClose={() => setBrowse(false)}
        changes={changes}
        onOpenFile={(f) => actions.open(f)}
      />
      {refs.length > 0 && (
        <section
          style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}
          data-zk="assistant-context-refs"
        >
          <SectionLabel>{t('assistantWorkbench.panel.references')}</SectionLabel>
          {refs.map((r) => (
            <div key={`${r.app}/${r.object}/${r.recordId ?? ''}`} style={{ padding: `0 ${px(tokens.space[2])}` }}>
              <TargetLink target={r} {...(onNavigate ? { onNavigate } : {})} />
            </div>
          ))}
        </section>
      )}
      {commandRule && conversationId && <CommandRuleSection conversationId={conversationId} />}
      {(usage?.kind === 'near' || usage?.kind === 'full') && (
        <section data-zk="assistant-context-usage">
          <WorkspaceUsageView usage={usage} />
        </section>
      )}
      {actions.modal}
    </aside>
  )
}
