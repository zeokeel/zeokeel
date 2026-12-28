import { useTranslation } from '@zeokeel/i18n'
import { Col, Divider, Form, Input, Radio, Row, Switch, Typography } from 'antd'
import { oidcCallbackUrl } from './oidcIdp.ts'

const P = 'oidc'

/** 内部 CA 证书（PEM）输入框：OIDC 与 LDAP 共用（ADR-550）。 */
export function CaCertField({ prefix }: { prefix: string }) {
  const { t } = useTranslation()
  return (
    <Form.Item name={[prefix, 'caCert']} label={t('idpLink.caCert')} extra={t('idpLink.caCertHint')}>
      <Input.TextArea
        rows={3}
        placeholder="-----BEGIN CERTIFICATE-----"
        style={{ fontFamily: 'monospace' }}
        spellCheck={false}
      />
    </Form.Item>
  )
}

/** 账号关联规则：OIDC 与 LDAP 共用（第 9.1 节；LDAP 另有 "目录中的邮箱已验证"）。 */
export function LinkRuleFields({ prefix, emailVerified = false }: { prefix: string; emailVerified?: boolean }) {
  const { t } = useTranslation()
  const sw = (k: string, extra: string) => (
    <Form.Item name={[prefix, k]} label={t(`idpLink.${k}`)} extra={extra} valuePropName="checked">
      <Switch />
    </Form.Item>
  )
  return (
    <>
      <Divider titlePlacement="start">{t('idpLink.title')}</Divider>
      {sw('linkEmail', t(emailVerified ? 'idpLink.linkEmailLdapHint' : 'idpLink.linkEmailHint'))}
      {emailVerified && sw('emailVerified', t('idpLink.emailVerifiedHint'))}
      {sw('linkUsername', t('idpLink.linkUsernameHint'))}
      {sw('existingUsersOnly', t('idpLink.existingUsersOnlyHint'))}
    </>
  )
}

/**
 * OIDC 身份源的结构化表单（字段在 Form 的 oidc.* 下，见 oidcIdp.ts OidcForm；ADR-550）：
 * 回调地址、签发方与客户端、账号关联、声明映射、内部 CA 证书与手工端点。
 */
export function OidcIdpFields({ id }: { id?: string | undefined }) {
  const { t } = useTranslation()
  const origin = typeof window === 'undefined' ? '' : window.location.origin
  const callback = oidcCallbackUrl(origin, id)
  const text = (k: string, extra?: string, required = false, placeholder?: string) => (
    <Form.Item
      name={[P, k]}
      label={t(`oidcIdp.${k}`)}
      {...(extra ? { extra } : {})}
      {...(required ? { rules: [{ required: true, whitespace: true }] } : {})}
    >
      <Input {...(placeholder ? { placeholder } : {})} />
    </Form.Item>
  )
  return (
    <div data-zk="oidc-idp-fields">
      <Divider titlePlacement="start">{t('oidcIdp.connection')}</Divider>
      <Form.Item label={t('oidcIdp.callback')} extra={t('oidcIdp.callbackHint')}>
        {callback ? (
          <Typography.Text code copyable={{ text: callback }} data-zk="oidc-callback">
            {callback}
          </Typography.Text>
        ) : (
          <Typography.Text type="secondary">{t('oidcIdp.callbackPending')}</Typography.Text>
        )}
      </Form.Item>
      {text('issuer', t('oidcIdp.issuerHint'), true, 'https://sso.example.com/realms/corp')}
      {text('clientId', undefined, true)}
      {text('scopes', t('oidcIdp.scopesHint'))}
      <Form.Item name={[P, 'tokenAuthMethod']} label={t('oidcIdp.tokenAuthMethod')}>
        <Radio.Group
          options={(['client_secret_basic', 'client_secret_post'] as const).map((v) => ({
            value: v,
            label: t(`oidcIdp.tokenAuthMethodName.${v}`),
          }))}
        />
      </Form.Item>
      <CaCertField prefix={P} />
      <LinkRuleFields prefix={P} />
      <Divider titlePlacement="start">{t('oidcIdp.claims')}</Divider>
      <Typography.Paragraph type="secondary">{t('oidcIdp.claimsHint')}</Typography.Paragraph>
      <Row gutter={12}>
        {(
          [
            ['usernameClaim', 'preferred_username'],
            ['emailClaim', 'email'],
            ['nameClaim', 'name'],
            ['emailVerifiedClaim', 'email_verified'],
            ['subjectClaim', 'sub'],
          ] as const
        ).map(([k, ph]) => (
          <Col key={k} xs={24} sm={12}>
            <Form.Item name={[P, k]} label={t(`oidcIdp.${k}`)}>
              <Input placeholder={ph} />
            </Form.Item>
          </Col>
        ))}
      </Row>
      <Form.Item
        name={[P, 'useUserInfo']}
        label={t('oidcIdp.useUserInfo')}
        extra={t('oidcIdp.useUserInfoHint')}
        valuePropName="checked"
      >
        <Switch />
      </Form.Item>
      <Form.Item
        name={[P, 'manualEndpoints']}
        label={t('oidcIdp.manualEndpoints')}
        extra={t('oidcIdp.manualEndpointsHint')}
        valuePropName="checked"
      >
        <Switch />
      </Form.Item>
      <Form.Item noStyle shouldUpdate>
        {({ getFieldValue }) =>
          getFieldValue([P, 'manualEndpoints']) === true && (
            <>
              {text('authorizationEndpoint', undefined, true)}
              {text('tokenEndpoint', undefined, true)}
              {text('jwksUri', undefined, true)}
              {text('userinfoEndpoint')}
            </>
          )
        }
      </Form.Item>
    </div>
  )
}
