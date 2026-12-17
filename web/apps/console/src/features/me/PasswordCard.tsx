import { useQuery } from '@tanstack/react-query'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { Button, Card, Form, Input, Typography } from 'antd'
import { useAction } from '../../shared/useAction.ts'

interface PasswordForm {
  current: string
  next: string
  confirm: string
}

/** 安全设置中的 "修改密码"（POST /auth/password，ADR-120）；没有本地密码的账号（单点登录、目录账号）不显示。 */
export function PasswordCard() {
  const { t } = useTranslation()
  const client = useApiClient()
  const { busy, run, message } = useAction()
  const [form] = Form.useForm<PasswordForm>()
  const session = useQuery({ queryKey: ['auth.session'], queryFn: () => client.auth.session() })
  if (session.data?.localPassword === false) return null
  const submit = async () => {
    const v = await form.validateFields()
    await run(async () => {
      await client.auth.changePassword({ currentPassword: v.current, newPassword: v.next })
      form.resetFields()
      void message.success(t('mobileMe.passwordSaved'))
    })
  }
  return (
    <Card title={t('mobileMe.password')} data-zk="password-card">
      <Typography.Paragraph type="secondary">{t('mobileMe.passwordIntro')}</Typography.Paragraph>
      <Form form={form} layout="vertical" style={{ maxWidth: 400 }}>
        <Form.Item name="current" label={t('mobileMe.passwordCurrent')} rules={[{ required: true }]}>
          <Input.Password autoComplete="current-password" />
        </Form.Item>
        <Form.Item
          name="next"
          label={t('mobileMe.passwordNew')}
          extra={t('mobileMe.passwordHint')}
          rules={[
            { required: true },
            { min: 10, message: t('mobileMe.passwordProblem.short') },
            ({ getFieldValue }) => ({
              validator: (_r, v?: string) =>
                v && v === getFieldValue('current')
                  ? Promise.reject(new Error(t('mobileMe.passwordProblem.same')))
                  : Promise.resolve(),
            }),
          ]}
        >
          <Input.Password autoComplete="new-password" />
        </Form.Item>
        <Form.Item
          name="confirm"
          label={t('mobileMe.passwordConfirm')}
          dependencies={['next']}
          rules={[
            { required: true },
            ({ getFieldValue }) => ({
              validator: (_r, v?: string) =>
                !v || v === getFieldValue('next')
                  ? Promise.resolve()
                  : Promise.reject(new Error(t('mobileMe.passwordProblem.mismatch'))),
            }),
          ]}
        >
          <Input.Password autoComplete="new-password" />
        </Form.Item>
        <Button type="primary" loading={busy} onClick={() => void submit()} data-action="change-password">
          {t('mobileMe.passwordSave')}
        </Button>
      </Form>
    </Card>
  )
}
