import type { BiCredentialsOutput } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { ConfirmButton, tokens } from '@zeokeel/ui'
import { Card, Typography } from 'antd'
import { useState } from 'react'
import { useParams } from 'react-router'
import { SecretOnce } from '../../shared/SecretOnce.tsx'
import { idem, useAction } from '../../shared/useAction.ts'

/** /apps/:app/admin/bi：BI 凭据重置（<app>.bi.credentials.reset，P1，第 6.18 节；high、需要人工确认）。新密码只显示一次。 */
export function BiPage() {
  const { app = '' } = useParams()
  const { t } = useTranslation()
  const client = useApiClient()
  const { busy, run } = useAction()
  const [cred, setCred] = useState<BiCredentialsOutput | null>(null)
  return (
    <Card title={t('bi.title')}>
      <Typography.Paragraph>{t('bi.intro')}</Typography.Paragraph>
      <ConfirmButton
        danger
        loading={busy}
        confirm={{ title: t('bi.resetConfirm') }}
        onConfirm={() =>
          void run(async () => {
            setCred(await client.call<BiCredentialsOutput>(`${app}.bi.credentials.reset`, {}, idem()))
          })
        }
      >
        {t('bi.reset')}
      </ConfirmButton>
      {cred && (
        <div style={{ marginTop: tokens.space[4] }}>
          <SecretOnce
            items={[
              { label: t('bi.schema'), value: cred.schema },
              { label: t('bi.username'), value: cred.username },
              { label: t('bi.password'), value: cred.password },
            ]}
          />
        </div>
      )}
    </Card>
  )
}
