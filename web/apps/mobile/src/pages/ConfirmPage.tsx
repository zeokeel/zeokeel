import { useTranslation } from '@zeokeel/i18n'
import { useParams } from 'react-router'
import { ConfirmPanel } from '../confirm/ConfirmPanel.tsx'
import { Page } from '../layout/Page.tsx'

/** /confirm/:id（第 12.4 节）：移动端打开确认链接。 */
export function ConfirmPage() {
  const { id = '' } = useParams()
  const { t } = useTranslation()
  return (
    <Page title={t('confirm.title')} back={false}>
      <ConfirmPanel id={id} />
    </Page>
  )
}
