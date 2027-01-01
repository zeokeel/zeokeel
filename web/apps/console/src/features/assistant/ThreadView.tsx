import {
  CheckCircleOutlined,
  DownloadOutlined,
  EyeOutlined,
  FolderAddOutlined,
  LinkOutlined,
  MinusCircleOutlined,
  PauseCircleOutlined,
} from '@ant-design/icons'
import { useQuery } from '@tanstack/react-query'
import {
  type AgentPendingEffect,
  type AppItemV2,
  type AssistantFileItem,
  assistantThread,
  cancelAgentTask,
  type FileChange,
  type FileChangeInfo,
  getAgentTask,
  listAssistantFiles,
  requestAssistantDownload,
  resolveAgentTaskEffect,
  resumeAgentTask,
  startBrowserDownload,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { type FileGetOutput, submitDownload, useApiClient, useManifest } from '@zeokeel/renderer'
import { ConfirmButton, cssVar, errorText, px, tokens } from '@zeokeel/ui'
import { Alert, App, Button, Space, Typography } from 'antd'
import { type ReactNode, useState } from 'react'
import { Link } from 'react-router'
import { ConfirmPanel } from '../../confirm/ConfirmPanel.tsx'
import { useApps } from '../../shared/apps.ts'
import { idem } from '../../shared/useAction.ts'
import { AlwaysAllowAction, AutoRuleNotice } from './AlwaysAllow.tsx'
import './aiwork.css'
import { AnswerMarkdown } from './AnswerMarkdown.tsx'
import { AnswerCard } from './AssistantAnswerCard.tsx'
import { SentAttachments } from './AttachmentCards.tsx'
import { BrowserChatConfirmations, BrowserConnectPrompt } from './BrowserChatParts.tsx'
import { FormChatCard, StepCards } from './ChatCards.tsx'
import { ChangeTag, FilePreviewDrawer, type PreviewTarget } from './FilePreviewDrawer.tsx'
import { FileTypeIcon } from './FileTypeIcon.tsx'
import { MemorySavedNote } from './MemorySavedNote.tsx'
import type { ThreadMessageActions } from './MessageActions.tsx'
import { ProcessFilesFold } from './ProcessFilesFold.tsx'
import { ProcessGroupView } from './ProcessGroup.tsx'
import type { ChatEntry, ConversationState, ToolTarget } from './personalAssistant.ts'
import { SaveToRecordDialog, type SaveToRecordFile } from './SaveToRecordDialog.tsx'
import { PlanCard, StepGroup, StepRow } from './StepTimeline.tsx'
import { StreamingAnswer, StreamStatus } from './StreamParts.tsx'
import { taskFilesKey } from './useAssistantThread.ts'
import { ReplyCitations } from './WebToolDetail.tsx'
import { formatBytes } from './workbench.ts'

const { groupProcess, isTerminalTaskState, toolTargetHref } = assistantThread

type TFunc = ReturnType<typeof useTranslation>['t']

/** 应用与对象的显示名（不显示内部键；对象名经应用清单本地化）。 */
function useTargetNames(t: ToolTarget): { app: string; object: string } {
  const apps = useApps()
  const manifest = useManifest(t.app)
  const app = ((apps.data ?? []) as AppItemV2[]).find((a) => a.key === t.app)
  const obj = manifest.data?.objects?.[t.object]
  return { app: app?.name || t.app, object: (typeof obj?.title === 'string' && obj.title) || t.object }
}

/** "打开商机列表 / 打开这条商机"：点开到应用对应页面（人工继续）。 */
export function TargetLink({ target, onNavigate }: { target: ToolTarget; onNavigate?: () => void }) {
  const { t } = useTranslation()
  const names = useTargetNames(target)
  return (
    <Link
      to={toolTargetHref(target)}
      data-action="assistant-open-target"
      data-target={`${target.app}/${target.object}${target.recordId ? `/${target.recordId}` : ''}`}
      onClick={onNavigate}
      style={{ display: 'inline-flex', alignItems: 'center', gap: tokens.space[1], color: cssVar('color.primary') }}
    >
      <LinkOutlined aria-hidden="true" />
      {target.recordId
        ? t('assistantWorkbench.tool.openRecord', { object: names.object })
        : t('assistantWorkbench.tool.openList', { object: names.object })}
      <span style={{ color: cssVar('color.textTertiary') }}>
        {t('assistantWorkbench.tool.inApp', { app: names.app })}
      </span>
    </Link>
  )
}

/** 外部服务尚未授权："去授权" 直达外部授权页中该服务（ADR-236）。 */
export function ConnectLink({ url, onNavigate }: { url: string; onNavigate?: (() => void) | undefined }) {
  const { t } = useTranslation()
  return (
    <Link
      to={url}
      data-action="assistant-go-connect"
      onClick={onNavigate}
      style={{ display: 'inline-flex', alignItems: 'center', gap: tokens.space[1], color: cssVar('color.primary') }}
    >
      <LinkOutlined aria-hidden="true" />
      {t('personalAssistant.tool.goConnect')}
    </Link>
  )
}

// ---------- 文件 ----------

/** 下载 / 预览一个文件：工作区文件经下载令牌流式下载（ADR-299）；应用附件经 <app>.file.get。 */
export function useFileActions(changes?: ReadonlyMap<string, FileChangeInfo>) {
  const client = useApiClient()
  const { t } = useTranslation()
  const { message } = App.useApp()
  const [busy, setBusy] = useState<string | undefined>()
  const [saveTo, setSaveTo] = useState<SaveToRecordFile | undefined>()
  // 预览侧栏（ADR-347）：工作区文件一律在侧栏打开，按格式由服务端决定形态
  const [preview, setPreview] = useState<PreviewTarget | undefined>()
  const download = async (f: AssistantFileItem) => {
    setBusy(f.path)
    try {
      if (f.appFile) {
        const out = await client.call<FileGetOutput>(`${f.appFile.app}.file.get`, { fileId: f.appFile.fileId })
        submitDownload(out)
        return
      }
      const d = await requestAssistantDownload(client, { path: f.path })
      startBrowserDownload(d.url, d.name)
    } catch (e) {
      void message.error(`${t('assistantWorkbench.files.failed')}：${errorText(t, e)}`)
    } finally {
      setBusy(undefined)
    }
  }
  const open = (f: Pick<AssistantFileItem, 'path' | 'name'> & { change?: string | undefined }) => {
    const known = changes?.get(f.path)
    const own =
      f.change === 'created' || f.change === 'modified' || f.change === 'changed' ? (f.change as FileChange) : undefined
    setPreview({ path: f.path, name: f.name, change: known?.change ?? own, diffs: known?.diffs })
  }
  const dialogs = (
    <>
      <FilePreviewDrawer
        target={preview}
        onClose={() => setPreview(undefined)}
        onSaveTo={(p) => setSaveTo({ path: p.path, name: p.name })}
      />
      <SaveToRecordDialog file={saveTo} onClose={() => setSaveTo(undefined)} />
    </>
  )
  const saveToRecord = (f: AssistantFileItem) => setSaveTo({ path: f.path, name: f.name })
  return { busy, download, open, modal: dialogs, saveToRecord }
}

/** 文件卡片：名称、大小、下载、可预览格式的预览。 */
export function FileCard({
  file,
  actions,
  canRead,
}: {
  file: AssistantFileItem
  actions: ReturnType<typeof useFileActions>
  canRead: boolean
}) {
  const { t } = useTranslation()
  const readable = canRead || !!file.appFile
  const previewable = canRead && file.source === 'workspace'
  return (
    <div
      data-zk="assistant-file-card"
      data-path={file.path}
      className="zk-file-card"
      style={{
        display: 'flex',
        alignItems: 'center',
        flexWrap: 'wrap',
        gap: tokens.space[2],
        padding: `${px(tokens.space[2])} ${px(tokens.space[3])}`,
        border: `solid ${cssVar('color.border')}`,
        borderWidth: 1,
        borderRadius: tokens.radius.control,
        background: cssVar('color.bgContainer'),
        minWidth: 0,
      }}
    >
      <FileTypeIcon name={file.name} style={{ fontSize: tokens.font.size.lg }} />
      <div style={{ display: 'flex', flexDirection: 'column', minWidth: 0, flex: 1 }}>
        {/* 窄栏里文件名可换行，不被标签和按钮挤没（r6ws 反馈） */}
        {previewable ? (
          <button
            type="button"
            className="zk-text-link"
            data-action="assistant-file-open"
            title={file.path}
            onClick={() => actions.open(file)}
            style={{
              overflowWrap: 'anywhere',
              color: cssVar('color.text'),
              background: 'none',
              border: 0,
              padding: 0,
              font: 'inherit',
              cursor: 'pointer',
              textAlign: 'start',
            }}
          >
            {file.name}
          </button>
        ) : (
          <span title={file.path} style={{ overflowWrap: 'anywhere', color: cssVar('color.text') }}>
            {file.name}
          </span>
        )}
        <span
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'center',
            gap: tokens.space[1],
            fontSize: tokens.font.size.xs,
            color: cssVar('color.textTertiary'),
          }}
        >
          {file.change && (
            <ChangeTag
              change={file.change === 'created' || file.change === 'modified' ? (file.change as FileChange) : 'changed'}
            />
          )}
          {formatBytes(file.bytes)}
          {file.appFile ? ` · ${t('assistantWorkbench.files.fromApp')}` : ''}
          {readable ? '' : ` · ${t('assistantWorkbench.files.notDownloadable')}`}
        </span>
      </div>
      <div
        className="zk-file-card-actions"
        style={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: tokens.space[1] }}
      >
        {previewable && (
          <Button
            size="small"
            type="text"
            icon={<EyeOutlined />}
            data-action="assistant-file-preview"
            loading={actions.busy === file.path}
            onClick={() => actions.open(file)}
            aria-label={t('assistantWorkbench.files.preview')}
            title={t('assistantWorkbench.files.preview')}
          />
        )}
        {canRead && file.source === 'workspace' && (
          <Button
            size="small"
            type="text"
            icon={<FolderAddOutlined />}
            data-action="assistant-file-save-to"
            onClick={() => actions.saveToRecord(file)}
            title={t('assistantFiles.saveTo')}
          >
            {t('assistantFiles.saveTo')}
          </Button>
        )}
        {readable && (
          <Button
            size="small"
            icon={<DownloadOutlined />}
            data-action="assistant-file-download"
            loading={actions.busy === file.path}
            onClick={() => void actions.download(file)}
          >
            {t('assistantWorkbench.files.download')}
          </Button>
        )}
      </div>
    </div>
  )
}

/** 某个任务产出的文件（任务结束后读取）。 */
export function useTaskFiles(taskId: string, enabled: boolean) {
  const client = useApiClient()
  return useQuery({
    queryKey: taskFilesKey(taskId),
    enabled,
    retry: false,
    staleTime: 30_000,
    queryFn: ({ signal }) => listAssistantFiles(client, { taskId, signal }),
  })
}

function TaskFiles({ taskId, actions }: { taskId: string; actions: ReturnType<typeof useFileActions> }) {
  const q = useTaskFiles(taskId, true)
  const items = q.data?.items ?? []
  const canRead = q.data?.workspace.available === true
  // 交付物与改动过的员工文件照常列出；助理过程文件折叠成一行（ADR-362）
  if (items.length === 0 && !q.data?.hiddenCount) return null
  return (
    <div data-zk="assistant-task-files" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
      {items.map((f) => (
        <FileCard key={f.path} file={f} actions={actions} canRead={canRead} />
      ))}
      <ProcessFilesFold
        taskId={taskId}
        count={q.data?.hiddenCount}
        renderFile={(f) => <FileCard key={f.path} file={f} actions={actions} canRead={canRead} />}
      />
    </div>
  )
}

// ---------- 等待、阻塞、失败 ----------

function CardBox({ tone, children, zk }: { tone: 'warning' | 'error' | 'neutral'; children: ReactNode; zk: string }) {
  const border =
    tone === 'error' ? cssVar('color.error') : tone === 'warning' ? cssVar('color.warning') : cssVar('color.border')
  return (
    <div
      data-zk={zk}
      style={{
        display: 'flex',
        flexDirection: 'column',
        gap: tokens.space[2],
        padding: tokens.space[3],
        borderRadius: tokens.radius.card,
        border: `solid ${border}`,
        borderWidth: 1,
        background: cssVar('color.bgContainer'),
      }}
    >
      {children}
    </div>
  )
}

function CardTitle({ children }: { children: ReactNode }) {
  return <span style={{ fontWeight: tokens.font.weight.semibold, color: cssVar('color.text') }}>{children}</span>
}

/** origin_changed 的来源（ADR-243：按来源讲清原因）。 */
const ORIGIN_REASONS = ['sandbox_output', 'browser_page', 'file_content', 'inbound_email', 'external_tool'] as const

/**
 * 确认卡的提示行（N1，ADR-373）：有专门说明的确认（如技能步骤确认 "技能「xx」执行到第 N 步，需要你确认后继续。"）
 * 用它，其余用通用说明。
 */
export function ConfirmHint({ intro }: { intro: string | undefined }) {
  const { t } = useTranslation()
  return (
    <Typography.Text type="secondary" data-zk="assistant-confirm-hint">
      {intro ?? t('assistantWorkbench.waiting.confirmHint')}
    </Typography.Text>
  )
}

/** 等待确认 / 审批：确认直接在对话里处理（与确认页同一组件），审批给待办链接；处理后收起。 */
function WaitingCard({ entry, outbound }: { entry: ChatEntry; outbound?: boolean }) {
  const { t } = useTranslation()
  const n = entry.notice ?? {}
  if (n.resolved && outbound && !n.abandoned && n.waitingForType === 'confirmation' && n.waitingId) {
    // 对外发送（connector_send，ADR-406）：处理后不收起——逐项结果、失败原因与 "重试失败的" 仍在对话里
    return (
      <CardBox tone="neutral" zk="assistant-batch-outcome">
        <Space wrap style={{ justifyContent: 'space-between', width: '100%' }}>
          <CardTitle>{t('batchConfirm.resultTitle')}</CardTitle>
          <Link
            to={`/confirm/${encodeURIComponent(n.waitingId)}`}
            target="_blank"
            data-action="assistant-confirm-open-page"
          >
            {t('assistantWorkbench.waiting.openPage')}
          </Link>
        </Space>
        <ConfirmPanel id={n.waitingId} variant="inline" />
      </CardBox>
    )
  }
  if (n.resolved) {
    // 等待中被停止（B6，ADR-368）：不说 "助理继续中"
    return (
      <div
        data-zk="assistant-waiting-resolved"
        data-abandoned={n.abandoned ? 'true' : undefined}
        style={{ display: 'flex', alignItems: 'center', gap: tokens.space[2], color: cssVar('color.textSecondary') }}
      >
        {n.abandoned ? (
          <MinusCircleOutlined aria-hidden="true" />
        ) : (
          <CheckCircleOutlined aria-hidden="true" style={{ color: cssVar('color.success') }} />
        )}
        {t(n.abandoned ? 'assistantWorkbench.waiting.abandoned' : 'assistantWorkbench.waiting.resolved')}
      </div>
    )
  }
  if (n.waitingForType === 'confirmation' && n.waitingId) {
    return (
      <CardBox tone="warning" zk="assistant-confirm-card">
        <Space wrap style={{ justifyContent: 'space-between', width: '100%' }}>
          <CardTitle>{t('assistantWorkbench.waiting.confirmTitle')}</CardTitle>
          <Link
            to={`/confirm/${encodeURIComponent(n.waitingId)}`}
            target="_blank"
            data-action="assistant-confirm-open-page"
          >
            {t('assistantWorkbench.waiting.openPage')}
          </Link>
        </Space>
        <ConfirmPanel
          id={n.waitingId}
          variant="inline"
          renderHint={(intro) => <ConfirmHint intro={intro} />}
          labels={{ approve: t('assistantWorkbench.command.allow'), reject: t('assistantWorkbench.command.deny') }}
          renderExtra={({ approve, deciding }) => (
            <AlwaysAllowAction confirmationId={n.waitingId as string} deciding={deciding} approve={approve} />
          )}
        />
      </CardBox>
    )
  }
  const approval = n.waitingForType === 'approval'
  return (
    <CardBox tone="warning" zk="assistant-approval-card">
      <CardTitle>
        {approval ? t('assistantWorkbench.waiting.approvalTitle') : t('assistantWorkbench.waiting.genericTitle')}
      </CardTitle>
      <Typography.Text type="secondary">
        {approval ? t('assistantWorkbench.waiting.approvalHint') : t('assistantWorkbench.waiting.genericHint')}
      </Typography.Text>
      <div>
        <Link to="/todo" data-action="assistant-view-todo">
          {t('assistantWorkbench.waiting.viewTodo')}
        </Link>
      </div>
    </CardBox>
  )
}

function reasonText(t: TFunc, entry: ChatEntry): string {
  const n = entry.notice ?? {}
  return n.errorMessage?.trim() || t(`personalAssistant.taskReason.${n.errorReasonKey ?? 'other'}`)
}

/**
 * 中断的命令 / 操作（ADR-199）：显示命令内容与已有输出，让员工选择 "重新执行" 或 "跳过"
 * （platform.agent.task.resolve_effect）。没有中断项时不渲染。
 */
export function PendingEffects({
  taskId,
  effects,
  onResolved,
}: {
  taskId: string
  effects: readonly AgentPendingEffect[]
  onResolved?: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const [busy, setBusy] = useState<'rerun' | 'skip' | undefined>()
  const [error, setError] = useState<unknown>()
  if (effects.length === 0) return null
  const act = async (action: 'rerun' | 'skip') => {
    setBusy(action)
    setError(undefined)
    try {
      await resolveAgentTaskEffect(client, taskId, action, idem())
      void message.success(
        action === 'rerun' ? t('assistantWorkbench.effects.rerunDone') : t('assistantWorkbench.effects.skipDone'),
      )
      onResolved?.()
    } catch (e) {
      setError(e)
    } finally {
      setBusy(undefined)
    }
  }
  const mono = {
    margin: 0,
    padding: tokens.space[2],
    borderRadius: tokens.radius.control,
    background: cssVar('color.bgLayout'),
    fontFamily: tokens.font.familyMono,
    fontSize: tokens.font.size.xs,
    whiteSpace: 'pre-wrap',
    overflowWrap: 'anywhere',
    maxHeight: 200,
    overflowY: 'auto',
  } as const
  return (
    <div data-zk="assistant-pending-effects" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
      <span style={{ color: cssVar('color.textSecondary') }}>{t('assistantWorkbench.effects.hint')}</span>
      {effects.map((e) => (
        <div
          key={e.callId}
          data-zk="assistant-pending-effect"
          style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}
        >
          {e.command ? <pre style={mono}>{e.command}</pre> : <span>{t('assistantWorkbench.effects.operation')}</span>}
          {e.output && (
            <details>
              <summary
                style={{ cursor: 'pointer', color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}
              >
                {e.output.timedOut
                  ? t('assistantWorkbench.effects.timedOut')
                  : t('assistantWorkbench.effects.output', { code: e.output.exitCode ?? '-' })}
              </summary>
              <pre style={mono}>{[e.output.stdoutTail, e.output.stderrHead].filter(Boolean).join('\n')}</pre>
            </details>
          )}
        </div>
      ))}
      {error !== undefined && <Alert type="error" showIcon title={errorText(t, error)} />}
      <Space wrap>
        <ConfirmButton
          type="primary"
          data-action="assistant-effect-rerun"
          loading={busy === 'rerun'}
          confirm={{ title: t('assistantWorkbench.effects.rerunConfirm') }}
          onConfirm={() => void act('rerun')}
        >
          {t('assistantWorkbench.effects.rerun')}
        </ConfirmButton>
        <Button data-action="assistant-effect-skip" loading={busy === 'skip'} onClick={() => void act('skip')}>
          {t('assistantWorkbench.effects.skip')}
        </Button>
      </Space>
    </div>
  )
}

/** 阻塞：原因 + 继续 / 停止 / 详情（一张卡，不重复告警）。 */
function BlockedCard({ entry, active }: { entry: ChatEntry; active: boolean }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const [busy, setBusy] = useState<'resume' | 'stop' | undefined>()
  const [error, setError] = useState<unknown>()
  // 中断的命令：从任务详情取 pendingEffects（旧后端没有时退回 "继续 / 停止"）
  const detail = useQuery({
    queryKey: ['platform.agent.task.get', entry.taskId, 'effects'],
    enabled: active,
    retry: false,
    queryFn: ({ signal }) => getAgentTask(client, entry.taskId, { signal }),
  })
  const effects = detail.data?.pendingEffects ?? []
  const act = async (kind: 'resume' | 'stop') => {
    setBusy(kind)
    setError(undefined)
    try {
      if (kind === 'resume') await resumeAgentTask(client, entry.taskId, { acknowledgeEffects: true, ...idem() })
      else await cancelAgentTask(client, entry.taskId, idem())
      void message.success(
        kind === 'resume' ? t('assistantWorkbench.blocked.resumed') : t('assistantWorkbench.blocked.stopped'),
      )
    } catch (e) {
      setError(e)
    } finally {
      setBusy(undefined)
    }
  }
  // 达到单次任务上限（ADR-308）：上面已是助理的阶段性结论，一键 "继续" 追加一份，不需要核对数据的确认框。
  if (entry.notice?.errorReasonKey === 'budget_exhausted') {
    return (
      <CardBox tone="neutral" zk="assistant-budget-card">
        <Space size={tokens.space[2]}>
          <PauseCircleOutlined aria-hidden="true" style={{ color: cssVar('color.textSecondary') }} />
          <CardTitle>{t('assistantWorkbench.blocked.budgetTitle')}</CardTitle>
        </Space>
        <span data-zk="assistant-budget-reason" style={{ color: cssVar('color.textSecondary') }}>
          {reasonText(t, entry)}
        </span>
        {error !== undefined && <Alert type="error" showIcon title={errorText(t, error)} />}
        <Space wrap>
          {active && (
            <Button
              type="primary"
              data-action="assistant-budget-continue"
              loading={busy === 'resume'}
              onClick={() => void act('resume')}
            >
              {t('assistantWorkbench.blocked.budgetContinue')}
            </Button>
          )}
          <Link to={`/assistant/tasks/${encodeURIComponent(entry.taskId)}`} data-action="assistant-task-details">
            {t('assistantWorkbench.blocked.details')}
          </Link>
        </Space>
      </CardBox>
    )
  }
  return (
    <CardBox tone="error" zk="assistant-blocked-card">
      <Space size={tokens.space[2]}>
        <PauseCircleOutlined aria-hidden="true" style={{ color: cssVar('color.error') }} />
        <CardTitle>{t('assistantWorkbench.blocked.title')}</CardTitle>
      </Space>
      <span style={{ color: cssVar('color.textSecondary') }}>{reasonText(t, entry)}</span>
      {error !== undefined && <Alert type="error" showIcon title={errorText(t, error)} />}
      {active && effects.length > 0 && (
        <PendingEffects taskId={entry.taskId} effects={effects} onResolved={() => void detail.refetch()} />
      )}
      <Space wrap>
        {active && effects.length === 0 && (
          <>
            <ConfirmButton
              type="primary"
              data-action="assistant-blocked-resume"
              loading={busy === 'resume'}
              confirm={{
                title: t('assistantWorkbench.blocked.resumeConfirm'),
                description: t('assistantWorkbench.blocked.resumeConfirmDesc'),
              }}
              onConfirm={() => void act('resume')}
            >
              {t('assistantWorkbench.blocked.resume')}
            </ConfirmButton>
            <ConfirmButton
              danger
              data-action="assistant-blocked-stop"
              loading={busy === 'stop'}
              confirm={{ title: t('assistantWorkbench.blocked.stopConfirm') }}
              onConfirm={() => act('stop')}
            >
              {t('assistantWorkbench.blocked.stop')}
            </ConfirmButton>
          </>
        )}
        {active && effects.length > 0 && (
          <ConfirmButton
            danger
            data-action="assistant-blocked-stop"
            loading={busy === 'stop'}
            confirm={{ title: t('assistantWorkbench.blocked.stopConfirm') }}
            onConfirm={() => act('stop')}
          >
            {t('assistantWorkbench.blocked.stop')}
          </ConfirmButton>
        )}
        <Link to={`/assistant/tasks/${encodeURIComponent(entry.taskId)}`} data-action="assistant-task-details">
          {t('assistantWorkbench.blocked.details')}
        </Link>
      </Space>
    </CardBox>
  )
}

// ---------- 条目 ----------

function Bubble({ mine, children, zk }: { mine: boolean; children: ReactNode; zk: string }) {
  return (
    <div
      data-zk={zk}
      style={{
        alignSelf: mine ? 'flex-end' : 'stretch',
        maxWidth: mine ? '85%' : '100%',
        padding: mine ? `${px(tokens.space[2])} ${px(tokens.space[4])}` : `${px(tokens.space[1])} 0`,
        borderRadius: tokens.radius.card,
        background: mine ? cssVar('color.primaryBgSubtle') : 'transparent',
        color: cssVar('color.text'),
        whiteSpace: 'pre-wrap',
        overflowWrap: 'anywhere',
        fontSize: tokens.font.size.md - 1,
        lineHeight: 1.75,
      }}
    >
      {children}
    </div>
  )
}

export interface ThreadEntriesProps {
  chat: ConversationState
  onAnswered: (entryId: string | undefined, summary: string) => void
  onRetry?: (goal: string) => void
  /** 点开应用链接时（抽屉内可据此收起抽屉）。 */
  onNavigate?: () => void
  /** 回答操作栏与员工消息编辑重发的挂载点（ADR-331、332，见 MessageActions.tsx）。 */
  messageActions?: ThreadMessageActions | undefined
}

/**
 * 对话条目：你 / 助理（逐字）/ 步骤（业务标题 + 状态 + 应用去处）/ 追问 / 等待确认（内嵌确认）/ 阻塞（继续、停止）/
 * 失败（重试）/ 结果；任务完成后在该任务末尾显示产出的文件。
 */
export function ThreadEntries({ chat, onAnswered, onRetry, onNavigate, messageActions }: ThreadEntriesProps) {
  const { t } = useTranslation()
  const files = useFileActions()
  const goals = new Map<string, string>()
  for (const e of chat.entries) if (e.kind === 'user' && e.text) goals.set(e.taskId, e.text)
  // 有对外发送步骤（connector_send）的任务：确认处理后保留结果卡（ADR-406）
  const sendTasks = new Set<string>()
  for (const e of chat.entries) if (e.kind === 'tool' && e.capabilityId === 'connector_send') sendTasks.add(e.taskId)
  // 每轮回答上方只有一行 "处理过程"（ADR-367）：思考、步骤与中间说明合并，回答在它下面
  const items = groupProcess(chat.entries)
  const itemTask = (item: (typeof items)[number]) => (item.kind === 'process' ? item.taskId : item.entry.taskId)
  const lastItemOfTask = new Map<string, number>()
  items.forEach((item, i) => {
    lastItemOfTask.set(itemTask(item), i)
  })
  const nav = onNavigate ? { onNavigate } : {}
  return (
    <div data-zk="chat-entries" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
      {items.map((item, i) => {
        const taskId = itemTask(item)
        const taskState = chat.tasks?.[taskId]?.state
        const isLast = lastItemOfTask.get(taskId) === i
        const done = taskState === 'done' && isLast
        // 任务还在进行但助理已经交付了文件（present_files，ADR-361）：文件卡片立即出现在本任务最后一项之后
        const presented =
          !done && isLast && chat.entries.some((e) => e.taskId === taskId && e.file?.op === 'present' && !e.file.error)
        return (
          <div
            key={item.kind === 'process' ? item.id : item.entry.id}
            id={item.kind === 'process' ? item.id : `entry-${item.entry.id}`}
            data-task={taskId}
            style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}
          >
            {item.kind === 'process' ? (
              <>
                <ProcessGroupView group={item} taskState={taskState} {...nav} />
                {/* 记录 / 列表 / 图表卡片（ADR-275、276）：处理过程之后依次出现，不并入折叠 */}
                <StepCards steps={item.steps} {...nav} />
              </>
            ) : (
              renderEntry(item.entry)
            )}
            {(done || presented) && <TaskFiles taskId={taskId} actions={files} />}
            {item.kind !== 'process' && messageActions?.after(item.entry)}
          </div>
        )
      })}
      <BrowserChatConfirmations chat={chat} />
      {files.modal}
    </div>
  )

  function renderEntry(entry: ChatEntry): ReactNode {
    const taskState = chat.tasks?.[entry.taskId]?.state
    // 员工消息：复制 / 编辑重发（ADR-332），编辑中替换为编辑框
    const userBubble = (bubble: ReactNode) => (messageActions ? messageActions.user(entry, bubble) : bubble)
    switch (entry.kind) {
      case 'user':
        return (
          <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-end', gap: tokens.space[1] }}>
            {entry.text
              ? userBubble(
                  <Bubble mine zk="chat-user">
                    {entry.text}
                  </Bubble>,
                )
              : null}
            {entry.attachments && entry.attachments.length > 0 && (
              <SentAttachments items={entry.attachments} onOpen={(a) => files.open({ path: a.path, name: a.name })} />
            )}
            {entry.contextLabel && (
              <span
                data-zk="chat-user-context"
                style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}
              >
                {t('assistantWorkbench.entry.fromContext', { label: entry.contextLabel })}
              </span>
            )}
            {entry.pasted && (
              <span
                data-zk="chat-user-pasted"
                style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textTertiary') }}
              >
                {t('assistantWorkbench.entry.pasted')}
              </span>
            )}
          </div>
        )
      case 'assistant':
        // 正文文本流（平滑吐字、光标、思考过程、已停止）由 StreamingAnswer 处理（ADR-323～325）
        return (
          <StreamingAnswer
            entry={entry}
            render={(text, tail) => (
              <Bubble mine={false} zk="chat-assistant">
                <ReplyCitations entry={entry} />
                <AnswerMarkdown text={text} onNavigate={onNavigate} tail={tail} />
              </Bubble>
            )}
          />
        )
      case 'tool':
        // 浏览器插件不在线：给出「去连接浏览器」卡片（ADR-193）；其余步骤由 StepGroup 折叠呈现。
        if (entry.browser?.connect)
          return <BrowserConnectPrompt entry={entry} {...(onNavigate ? { onNavigate } : {})} />
        // 助理记住了一件事：轻提示 + 撤销（ADR-258）
        if (entry.memory?.op === 'saved' || entry.memory?.op === 'updated')
          return <MemorySavedNote entry={entry} {...(onNavigate ? { onNavigate } : {})} />
        return <StepRow entry={entry} taskState={taskState} now={Date.now()} onNavigate={onNavigate} />
      case 'plan':
        // 计划卡（ADR-328）：进行中的计划固定在输入框上方（ADR-501），对话流里不重复；结束后留一行记录
        if (!isTerminalTaskState(taskState)) return null
        return <PlanCard plan={entry.plan} active={false} defaultOpen={false} />
      case 'question':
        // 嵌入表单（present_form，ADR-277）
        if (entry.form) return <FormChatCard entry={entry} onAnswered={onAnswered} />
        return (
          <AnswerCard
            taskId={entry.taskId}
            entryId={entry.id}
            questions={entry.questions ?? []}
            answered={entry.answered}
            answerSummary={entry.answerSummary}
            onAnswered={onAnswered}
          />
        )
      case 'notice':
        switch (entry.noticeCode) {
          case 'waiting_approval':
            return <WaitingCard entry={entry} outbound={sendTasks.has(entry.taskId)} />
          case 'blocked':
            return <BlockedCard entry={entry} active={taskState === 'blocked'} />
          case 'failed': {
            const goal = goals.get(entry.taskId)
            return (
              <CardBox tone="error" zk="assistant-failed-card">
                <CardTitle>{t('assistantWorkbench.failed.title')}</CardTitle>
                <span style={{ color: cssVar('color.textSecondary') }}>{reasonText(t, entry)}</span>
                {goal && onRetry && (
                  <div>
                    <Button data-action="assistant-retry" onClick={() => onRetry(goal)}>
                      {t('assistantWorkbench.failed.retry')}
                    </Button>
                  </div>
                )}
              </CardBox>
            )
          }
          case 'auto_rule': {
            const r = entry.notice?.autoRule
            if (!r) return null
            return <AutoRuleNotice ruleId={r.ruleId} label={r.label} {...(r.title ? { title: r.title } : {})} />
          }
          case 'origin_changed':
            return (
              <span
                data-zk="chat-notice"
                data-code="origin_changed"
                style={{ color: cssVar('color.textTertiary'), fontSize: tokens.font.size.xs }}
              >
                {entry.notice?.originReason &&
                ORIGIN_REASONS.includes(entry.notice.originReason as (typeof ORIGIN_REASONS)[number])
                  ? t(`assistantWorkbench.originChangedBy.${entry.notice.originReason}`)
                  : t('assistantWorkbench.originChanged')}
              </span>
            )
          case 'cancelled':
            // 回复末尾已标注 "已停止"（ADR-324）时不再重复一行
            if (chat.entries.some((e) => e.kind === 'assistant' && e.taskId === entry.taskId && e.stopped)) return null
            return (
              <span data-zk="chat-notice" data-code="cancelled" style={{ color: cssVar('color.textTertiary') }}>
                {t('assistantWorkbench.cancelled')}
              </span>
            )
          case 'turn_failed': {
            const n = entry.notice ?? {}
            if (isTerminalTaskState(taskState) || taskState === 'blocked') return null
            return (
              <span data-zk="chat-notice" data-code="turn_failed" style={{ color: cssVar('color.textTertiary') }}>
                {n.retryable
                  ? t('assistantWorkbench.turnRetry')
                  : t('assistantWorkbench.turnFailed', {
                      reason: t(`personalAssistant.turnFail.${n.turnReasonKey ?? 'other'}`),
                    })}
              </span>
            )
          }
          default:
            return null
        }
      default:
        return (
          <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
            {entry.kind === 'result' && (
              <span
                data-zk="chat-result-label"
                style={{
                  fontSize: tokens.font.size.xs,
                  fontWeight: tokens.font.weight.medium,
                  color: cssVar('color.textSecondary'),
                  lineHeight: 1.5,
                }}
              >
                {t('assistantSteps.detail.result')}
              </span>
            )}
            <Bubble mine={false} zk="chat-result">
              <AnswerMarkdown
                text={entry.text?.trim() || t('assistantWorkbench.doneFallback')}
                onNavigate={onNavigate}
              />
            </Bubble>
          </div>
        )
    }
  }
}

// 步骤摘要、单步行与计划卡在 StepTimeline.tsx（ADR-327～330）；这里保留导出名供既有调用方使用。
export { StepGroup }

/** 进行中的任务在末尾显示思考态（脉动点 + "正在思考… / 正在整理结果…"，ADR-323）。 */
export function ThinkingRow({ chat }: { chat: ConversationState }) {
  return <StreamStatus chat={chat} />
}
