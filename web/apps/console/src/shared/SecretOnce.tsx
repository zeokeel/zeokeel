import { useTranslation } from '@zeokeel/i18n'
import { tokens } from '@zeokeel/ui'
import { Alert, Descriptions, Typography } from 'antd'

/** 只显示一次的凭据（OAuth 客户端密钥、BI 密码）：可复制，关闭后不可再查看。 */
export function SecretOnce({ items }: { items: Array<{ label: string; value: string | number | undefined }> }) {
  const { t } = useTranslation()
  return (
    <>
      <Alert type="warning" showIcon title={t('ops.showOnce')} style={{ marginBottom: tokens.space[3] }} />
      <Descriptions
        column={1}
        bordered
        size="small"
        items={items
          .filter((i) => i.value !== undefined && i.value !== '')
          .map((i) => ({
            key: i.label,
            label: i.label,
            children: (
              <Typography.Text code copyable>
                {String(i.value)}
              </Typography.Text>
            ),
          }))}
      />
    </>
  )
}
