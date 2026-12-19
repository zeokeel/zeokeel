import { useTranslation } from '@zeokeel/i18n'
import { useParams } from 'react-router'
import { ConfirmPanel } from '../../confirm/ConfirmPanel.tsx'
import { AuthPage } from './AuthPage.tsx'

/** /confirm/:id（第 12.4 节）：与登录页同一套玻璃场景，跟随明暗。 */
export function ConfirmPage() {
  const { id = '' } = useParams()
  const { t } = useTranslation()
  return (
    <AuthPage titleId="zk-confirm-title" title={t('confirm.title')} width={720}>
      <ConfirmPanel id={id} />
    </AuthPage>
  )
}
