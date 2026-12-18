import { useQuery } from '@tanstack/react-query'
import { getMyRuntime } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, tokens } from '@zeokeel/ui'
import { Alert, Progress } from 'antd'
import { Link } from 'react-router'
import { formatBytes } from '../../shared/bytes.ts'
import { type WorkspaceUsage, workspaceUsage } from './workbench.ts'

export const MY_RUNTIME_KEY = ['platform.runtime.mine'] as const

/** 本人运行环境与工作区用量（platform.runtime.mine）；读取失败时不显示（不影响对话）。 */
export function useWorkspaceUsage(): WorkspaceUsage | undefined {
  const client = useApiClient()
  const q = useQuery({
    queryKey: MY_RUNTIME_KEY,
    retry: false,
    staleTime: 30_000,
    queryFn: ({ signal }) => getMyRuntime(client, { signal }),
  })
  return q.data ? workspaceUsage(q.data) : undefined
}

/**
 * 工作区用量：进度条 + 已用 / 上限；将满与已满时提示并给出去清理文件的入口；
 * 运行环境未启用时显示后端的业务说明。filesLink=false 用在文件页本身（不再链接自己）。
 */
export function WorkspaceUsageView({
  usage,
  filesLink = true,
}: {
  usage: WorkspaceUsage | undefined
  filesLink?: boolean
}) {
  const { t } = useTranslation()
  if (!usage) return null
  if (usage.kind === 'disabled') {
    return (
      <Alert
        type="info"
        showIcon
        data-zk="workspace-usage"
        data-kind="disabled"
        title={t('assistantWorkbench.usage.disabledTitle')}
        description={usage.reason || t('assistantWorkbench.usage.disabledHint')}
      />
    )
  }
  const clean = filesLink ? (
    <Link to="/assistant/files" data-action="workspace-clean">
      {t('assistantWorkbench.usage.clean')}
    </Link>
  ) : undefined
  return (
    <div
      data-zk="workspace-usage"
      data-kind={usage.kind}
      style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}
    >
      <div
        style={{
          display: 'flex',
          justifyContent: 'space-between',
          fontSize: tokens.font.size.xs,
          color: cssVar('color.textSecondary'),
        }}
      >
        <span>{t('assistantWorkbench.usage.title')}</span>
        <span style={{ fontVariantNumeric: 'tabular-nums' }}>
          {/* B11：按 KB / MB / GB 换算，避免 "8MB/2048MB" */}
          {t('filePreview.usage', {
            used: formatBytes(usage.usedMB * 1024 * 1024),
            total: formatBytes(usage.limitMB * 1024 * 1024),
          })}
        </span>
      </div>
      <Progress
        percent={usage.usedMB > 0 ? Math.max(usage.percent, 1) : 0}
        showInfo={false}
        size="small"
        status={usage.kind === 'full' ? 'exception' : usage.kind === 'near' ? 'active' : 'normal'}
      />
      {!filesLink && usage.cpuCores !== undefined && usage.memoryMB !== undefined && (
        <span
          data-zk="runtime-limits-mine"
          style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}
        >
          {t('assistantWorkbench.usage.limits', {
            cpu: usage.cpuCores,
            memory: formatBytes(usage.memoryMB * 1024 * 1024),
          })}
        </span>
      )}
      {usage.kind !== 'ok' && (
        <Alert
          type={usage.kind === 'full' ? 'error' : 'warning'}
          showIcon
          title={usage.kind === 'full' ? t('assistantWorkbench.usage.full') : t('assistantWorkbench.usage.near')}
          {...(clean ? { action: clean } : {})}
        />
      )}
    </div>
  )
}
