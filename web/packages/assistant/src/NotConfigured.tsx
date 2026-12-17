import { useTranslation } from '@zeokeel/i18n'
import { EmptyState } from '@zeokeel/ui'
import { Button } from 'antd'

/** 模型接入参数不完整时的空状态（第 14.2 节 "助手未配置"）。 */
export function NotConfigured({ settingsHref }: { settingsHref?: string }) {
  const { t } = useTranslation()
  return (
    <div data-state="not-configured">
      <EmptyState
        illustration="start"
        title={t('assistant.notConfigured')}
        description={t('assistant.notConfiguredHint')}
        {...(settingsHref ? { action: <Button href={settingsHref}>{t('assistant.goSettings')}</Button> } : {})}
      />
    </div>
  )
}
