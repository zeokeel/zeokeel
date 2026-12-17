import { useTranslation } from '@zeokeel/i18n'
import {
  EmptyState,
  ErrorState,
  errorText,
  PickerSourceProvider,
  spaClick,
  useZkNavigate,
  ZkErrorBoundary,
} from '@zeokeel/ui'
import { Alert, Button, Card, Skeleton } from 'antd'
import type { ReactNode } from 'react'
import { useApiClient } from '../context.tsx'
import { useCapabilitySet, useCelEnv, useManifestQuery, usePicker } from '../hooks.ts'
import type { UiManifest } from '../manifest.ts'
import { useSiteBase } from '../site.tsx'

function ErrorBox({ error }: { error: unknown }) {
  const { t } = useTranslation()
  return <Alert type="error" showIcon title={errorText(t, error)} />
}

/** 记录加载失败（不存在、无权访问或平台错误）：错误态 + 返回列表；瞬时故障可重试（ADR-130）。 */
function RecordErrorBox({
  error,
  onRetry,
  listHref,
}: {
  error: unknown
  onRetry: () => void
  listHref?: string | undefined
}) {
  const { t } = useTranslation()
  const navigate = useZkNavigate()
  return (
    <Card>
      <ErrorState
        error={error}
        onRetry={onRetry}
        {...(listHref
          ? {
              action: (
                <Button href={listHref} onClick={spaClick(navigate, listHref)}>
                  {t('states.site.backToList')}
                </Button>
              ),
            }
          : {})}
      />
    </Card>
  )
}

/** 视图 / 对象不存在或无权访问（ADR-132）：不拼接内部标识，给出回到应用首页的入口。 */
function NotFoundBox({ app, kind }: { app: string; kind: 'view' | 'object' }) {
  const { t } = useTranslation()
  const base = useSiteBase(app)
  const navigate = useZkNavigate()
  return (
    <Card>
      <EmptyState
        illustration="search"
        title={t(kind === 'view' ? 'states.site.viewNotFound' : 'states.site.objectNotFound')}
        action={
          <Button type="primary" href={base} onClick={spaClick(navigate, base)}>
            {t('states.site.backHome')}
          </Button>
        }
      />
    </Card>
  )
}

/** 应用页面的公共数据：manifest、能力集合、CEL 环境、选择器数据来源。 */
function useAppScope(app: string) {
  const client = useApiClient()
  const manifest = useManifestQuery(client, app)
  const caps = useCapabilitySet(client, app)
  const env = useCelEnv(manifest.data)
  const picker = usePicker(client, app, manifest.data)
  return { client, manifest, caps, env, picker }
}

function Scoped({
  scope,
  resetKey,
  children,
}: {
  scope: ReturnType<typeof useAppScope>
  /** 区块错误边界的重置键（切换对象、视图、记录时清除错误）。 */
  resetKey?: string
  children: (m: UiManifest) => ReactNode
}) {
  if (scope.manifest.error) return <ErrorBox error={scope.manifest.error} />
  if (!scope.manifest.data || !scope.picker) return <Skeleton active />
  // 列表、表单、详情的区块级错误边界（ADR-260）：渲染异常只替换这一块，站点导航与页头照常可用
  return (
    <PickerSourceProvider source={scope.picker}>
      <ZkErrorBoundary resetKey={resetKey}>
        <ScopedBody m={scope.manifest.data} render={children} />
      </ZkErrorBoundary>
    </PickerSourceProvider>
  )
}

/** 在错误边界之内调用 Scoped 的渲染函数（函数体里的异常也能被捕获）。 */
function ScopedBody({ m, render }: { m: UiManifest; render: (m: UiManifest) => ReactNode }) {
  return <>{render(m)}</>
}

export { ErrorBox, NotFoundBox, RecordErrorBox, Scoped, useAppScope }
