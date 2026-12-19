import { hasAbility } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { usePermissionSet } from '@zeokeel/renderer'
import { tokens } from '@zeokeel/ui'
import { Alert } from 'antd'

/** 分级管理员的范围提示（ADR-096）：平台管理员与其他人不显示。 */
export function AdminScopeBanner() {
  const { t } = useTranslation()
  const perms = usePermissionSet()
  const scope = perms?.orgScope
  if (!scope?.length || hasAbility(perms, 'admin.overview')) return null
  return (
    <Alert
      type="info"
      showIcon
      data-zk="admin-scope-banner"
      style={{ marginBottom: tokens.space[4] }}
      title={t('orgAdmin.banner', { names: scope.map((s) => s.name).join('、') })}
    />
  )
}
