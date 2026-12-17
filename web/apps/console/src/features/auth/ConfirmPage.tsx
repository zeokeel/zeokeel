import { useTranslation } from '@zeokeel/i18n'
import { Card } from 'antd'
import { useParams } from 'react-router'
import { ConfirmPanel } from '../../confirm/ConfirmPanel.tsx'

/** /confirm/:id（第 12.4 节）。 */
export function ConfirmPage() {
  const { id = '' } = useParams()
  const { t } = useTranslation()
  return (
    <div style={{ maxWidth: 720, margin: '48px auto', padding: '0 16px' }}>
      <Card title={t('confirm.title')}>
        <ConfirmPanel id={id} />
      </Card>
    </div>
  )
}
