import { useQuery, useQueryClient } from '@tanstack/react-query'
import { type AppRoleItem, actAsStore } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { type SiteAppInfo, useApiClient } from '@zeokeel/renderer'
import { EnvBanner, tokens } from '@zeokeel/ui'
import { Button, Select, Typography } from 'antd'
import { useSyncExternalStore } from 'react'
import { Link } from 'react-router'

/** 当前应用的角色视角（actAsStore，按应用保存）。 */
export function useActAs(app: string): string | undefined {
  return useSyncExternalStore(
    actAsStore.subscribe,
    () => actAsStore.get(app),
    () => undefined,
  )
}

/**
 * 测试版标识（第 12.12.3 节）：顶部色带 + 可折叠提示条；应用管理员另有角色视角切换、生成示例数据、回到构建工作室。
 */
export function TestBanner({ app, info, admin }: { app: string; info: SiteAppInfo; admin: boolean }) {
  return <EnvBanner appName={info.branding.title} actions={admin ? <AdminActions app={app} /> : undefined} />
}

function AdminActions({ app }: { app: string }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const actAs = useActAs(app)
  const roles = useQuery({
    queryKey: [app, 'role.list', 'act-as'],
    // 以管理员本人身份列出测试版（草稿）中的角色
    queryFn: ({ signal }) => client.call<{ roles: AppRoleItem[] }>(`${app}.role.list`, {}, { signal, actAs: false }),
    staleTime: 60_000,
  })
  const options = [
    { value: '', label: t('site.actAsNone') },
    ...(roles.data?.roles ?? [])
      // 内置角色（负责人、开发者、业务管理员）不作为业务视角（第 6.20.3 节）
      .filter((r) => !r.builtin)
      .map((r) => ({ value: r.name, label: r.title || r.name })),
  ]
  const current = options.find((o) => o.value === actAs)
  const choose = (role: string) => {
    actAsStore.set(app, role || undefined)
    void qc.resetQueries({ predicate: (q) => !(q.queryKey[0] === app && q.queryKey[1] === 'role.list') })
  }
  const studio = `/studio/${encodeURIComponent(app)}`
  return (
    <>
      {actAs && (
        <Typography.Text strong style={{ color: 'inherit' }} data-zk="acting-as">
          {t('site.actingAs', { role: current?.label ?? actAs })}
        </Typography.Text>
      )}
      <Select
        size="small"
        aria-label={t('site.actAs')}
        value={actAs ?? ''}
        options={options}
        loading={roles.isPending}
        onChange={choose}
        style={{ minWidth: tokens.space[16] * 2 + tokens.space[8] }}
        popupMatchSelectWidth={false}
      />
      <Link to={`${studio}/test`}>
        <Button size="small">{t('site.seed')}</Button>
      </Link>
      <Link to={studio}>
        <Button size="small" type="link">
          {t('site.backToStudio')}
        </Button>
      </Link>
    </>
  )
}
