import type { ReauthChoices } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { tokens } from '@zeokeel/ui'
import { Button, Divider, Form, Input } from 'antd-mobile'

export interface ReauthPanelProps {
  choices: ReauthChoices
  onSubmit: (values: { password: string; code?: string }) => void
  onCancel: () => void
}

/**
 * 重新验证（移动端，第 9.2.4 节，ADR-089）：本地或目录账号输入密码；经 OIDC、企业微信、钉钉、飞书登录的用户
 * 跳转到对应身份源重新验证，完成后回到确认页。
 */
export function ReauthPanel({ choices, onSubmit, onCancel }: ReauthPanelProps) {
  const { t } = useTranslation()
  return (
    <div>
      {choices.idps.map((i) => (
        // 整页跳转到身份源：用链接而不是按钮（按钮不能嵌在链接中），样式沿用 antd-mobile 按钮
        <a
          key={i.id}
          href={i.href}
          className={`adm-button adm-button-block adm-button-shape-default ${choices.password ? 'adm-button-default' : 'adm-button-primary'}`}
          style={{ marginBottom: tokens.space[3], textAlign: 'center' }}
        >
          <span>{t('confirm.reauthWith', { name: i.name })}</span>
        </a>
      ))}
      {choices.password && choices.idps.length > 0 && <Divider>{t('confirm.reauthOr')}</Divider>}
      {choices.password ? (
        <Form
          layout="vertical"
          onFinish={onSubmit}
          footer={
            <div className="m-row">
              <Button block onClick={onCancel}>
                {t('common.cancel')}
              </Button>
              <Button block type="submit" color="primary">
                {t('confirm.reauth')}
              </Button>
            </div>
          }
        >
          <Form.Item name="password" label={t('login.password')} rules={[{ required: true }]}>
            <Input type="password" autoComplete="current-password" />
          </Form.Item>
          <Form.Item name="code" label={t('login.mfaCode')}>
            <Input autoComplete="one-time-code" inputMode="numeric" />
          </Form.Item>
        </Form>
      ) : (
        <Button block onClick={onCancel}>
          {t('common.cancel')}
        </Button>
      )}
    </div>
  )
}
