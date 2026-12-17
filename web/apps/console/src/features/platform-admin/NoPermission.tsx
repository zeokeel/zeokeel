import { useTranslation } from '@zeokeel/i18n'
import { EmptyState } from '@zeokeel/ui'
import { Button } from 'antd'
import { Link } from 'react-router'

/**
 * 直访管理页的角色守卫态（403 业务文案）：非授权角色（如普通用户直接访问 /admin/runtime、/admin/billing）时展示，
 * 不调用该页的管理能力、不渲染管理内容；提供「返回工作台」入口。页面自己负责在无权限时不挂载/不启用数据查询。
 */
export function NoPermission({
  pageKey,
  zk,
  descKey,
}: {
  pageKey: 'runtime' | 'billing' | 'browser'
  zk: string
  /** 自定义说明文案键（新页面不必改动 noAccess 文案表）。 */
  descKey?: string
}) {
  const { t } = useTranslation()
  return (
    <div data-zk={zk} data-state="forbidden" role="alert">
      <EmptyState
        size="large"
        illustration="search"
        title={t('noAccess.title')}
        description={t(descKey ?? `noAccess.${pageKey}Desc`)}
        action={
          <Link to="/" tabIndex={-1}>
            <Button type="primary" data-action="no-access-home">
              {t('noAccess.backHome')}
            </Button>
          </Link>
        }
      />
    </div>
  )
}
