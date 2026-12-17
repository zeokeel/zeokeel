import type { ReauthChoices } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { Button, Divider, Form, Input, Space } from 'antd'

export interface ReauthPanelProps {
  choices: ReauthChoices
  onSubmit: (values: { password: string; code?: string }) => void
  onCancel: () => void
}

/**
 * 重新验证（第 9.2.4 节，ADR-089）：本地或目录账号输入密码；经 OIDC、企业微信、钉钉、飞书登录的用户跳转到
 * 对应身份源重新验证，完成后回到确认页。
 */
export function ReauthPanel({ choices, onSubmit, onCancel }: ReauthPanelProps) {
  const { t } = useTranslation()
  return (
    <Space orientation="vertical" style={{ width: '100%' }}>
      {choices.idps.map((i) => (
        <Button key={i.id} block type={choices.password ? 'default' : 'primary'} href={i.href}>
          {t('confirm.reauthWith', { name: i.name })}
        </Button>
      ))}
      {choices.password && choices.idps.length > 0 && <Divider plain>{t('confirm.reauthOr')}</Divider>}
      {choices.password && (
        <Form layout="vertical" onFinish={onSubmit}>
          <Form.Item name="password" label={t('login.password')} rules={[{ required: true }]}>
            <Input.Password autoComplete="current-password" autoFocus={choices.idps.length === 0} />
          </Form.Item>
          <Form.Item name="code" label={t('login.mfaCode')}>
            <Input autoComplete="one-time-code" inputMode="numeric" />
          </Form.Item>
          <Space>
            <Button type="primary" htmlType="submit">
              {t('confirm.reauth')}
            </Button>
            <Button onClick={onCancel}>{t('common.cancel')}</Button>
          </Space>
        </Form>
      )}
      {!choices.password && <Button onClick={onCancel}>{t('common.cancel')}</Button>}
    </Space>
  )
}
