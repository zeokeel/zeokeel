import { useTranslation } from '@zeokeel/i18n'
import { EmptyState } from '@zeokeel/ui'
import { Button } from 'antd-mobile'
import { useNavigate } from 'react-router'
import { Page } from '../layout/Page.tsx'

/** 页面不存在：插画 + 说明 + 回到首页（ADR-131）。 */
export function NotFoundPage() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  return (
    <Page>
      <EmptyState
        illustration="search"
        title={t('common.notFound')}
        action={
          <Button color="primary" onClick={() => navigate('/')}>
            {t('mobile.site.myApps')}
          </Button>
        }
      />
    </Page>
  )
}
