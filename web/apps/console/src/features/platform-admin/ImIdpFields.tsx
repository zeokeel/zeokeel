import { useTranslation } from '@zeokeel/i18n'
import { tokens } from '@zeokeel/ui'
import { Alert, Checkbox, Col, Divider, Form, Input, Radio, Row, Select, Switch, Typography } from 'antd'
import { type ImKind, imCallbackUrl, imTrustedHost } from './imIdp.ts'

const P = 'im'

/**
 * 企业微信 / 钉钉 / 飞书身份源的结构化表单（字段在 Form 的 im.* 下，见 imIdp.ts ImIdpForm）：
 * 应用凭据、回调地址与可信域名、登录方式、账号关联、工作通知与组织同步（规格第 9.1.2 节，ADR-083、084、085）。
 */
export function ImIdpFields({ kind, id, hasSecret }: { kind: ImKind; id?: string | undefined; hasSecret: boolean }) {
  const { t } = useTranslation()
  const name = t(`idp.kinds.${kind}`)
  const origin = typeof window === 'undefined' ? '' : window.location.origin
  // 编辑已有身份源：应用凭据由企业应用统一管理（第 23.6.1 节，ADR-381、386），这里只引用
  const ref = !!id && hasSecret
  const callback = imCallbackUrl(origin, id)
  return (
    <div data-zk="im-idp-fields" data-kind={kind}>
      <Divider titlePlacement="start">{t('imIdp.login')}</Divider>
      {ref ? (
        <Form.Item label={t('imIdp.appRef')} data-zk="im-idp-app-ref">
          {/* 隐藏字段保留原值，保存时整体提交 */}
          <Form.Item name={[P, 'clientId']} hidden>
            <Input />
          </Form.Item>
          <Form.Item name={[P, 'agentId']} hidden>
            <Input />
          </Form.Item>
          <Form.Item name={[P, 'corpId']} hidden>
            <Input />
          </Form.Item>
          <Form.Item noStyle shouldUpdate>
            {({ getFieldValue }) => (
              <Typography.Text>
                {t(`imIdp.clientId.${kind}`)}：{String(getFieldValue([P, 'clientId']) ?? '')}
              </Typography.Text>
            )}
          </Form.Item>
          <Typography.Text type="secondary" style={{ display: 'block' }}>
            {t('imIdp.appRefEdit')}
          </Typography.Text>
        </Form.Item>
      ) : (
        <>
          <Alert type="info" showIcon style={{ marginBottom: tokens.space[4] }} title={t('imIdp.appRefNew')} />
          <Form.Item
            name={[P, 'clientId']}
            label={t(`imIdp.clientId.${kind}`)}
            extra={t(`imIdp.clientIdHint.${kind}`)}
            rules={[{ required: true, whitespace: true }]}
          >
            <Input autoComplete="off" />
          </Form.Item>
          {kind !== 'feishu' && (
            <Form.Item
              name={[P, 'agentId']}
              label={t('imIdp.agentId')}
              extra={t(`imIdp.agentIdHint.${kind}`)}
              rules={[
                { required: kind === 'wecom', whitespace: true },
                { pattern: /^\d+$/, message: t('imIdp.agentIdInvalid') },
              ]}
            >
              <Input inputMode="numeric" autoComplete="off" />
            </Form.Item>
          )}
          {kind === 'dingtalk' && (
            <Form.Item name={[P, 'corpId']} label={t('imIdp.corpId')}>
              <Input autoComplete="off" />
            </Form.Item>
          )}
        </>
      )}
      {kind === 'feishu' && (
        <Row gutter={12}>
          <Col xs={24} sm={12}>
            <Form.Item name={[P, 'domain']} label={t('imIdp.domain')}>
              <Radio.Group
                options={(['feishu', 'lark'] as const).map((v) => ({ value: v, label: t(`imIdp.domains.${v}`) }))}
              />
            </Form.Item>
          </Col>
          <Col xs={24} sm={12}>
            <Form.Item name={[P, 'subjectField']} label={t('imIdp.subjectField')} extra={t('imIdp.subjectFieldHint')}>
              <Select
                options={(['user_id', 'union_id', 'open_id'] as const).map((v) => ({
                  value: v,
                  label: t(`imIdp.subjectFields.${v}`),
                }))}
              />
            </Form.Item>
          </Col>
        </Row>
      )}
      {!ref && (
        <>
          <Form.Item
            name={[P, 'appSecret']}
            label={t('imIdp.appSecret')}
            {...(hasSecret ? { extra: t('imIdp.appSecretKeep') } : {})}
            rules={[{ required: !hasSecret, whitespace: true }]}
          >
            <Input.Password autoComplete="new-password" />
          </Form.Item>
          {kind === 'wecom' && (
            <Form.Item
              name={[P, 'contactSecret']}
              label={t('imIdp.contactSecret')}
              extra={t('imIdp.contactSecretHint')}
            >
              <Input.Password autoComplete="new-password" />
            </Form.Item>
          )}
        </>
      )}
      <Form.Item label={t('imIdp.callback')} extra={t('imIdp.callbackHint', { name })}>
        {callback ? (
          <Typography.Text code copyable={{ text: callback }} data-zk="im-callback">
            {callback}
          </Typography.Text>
        ) : (
          <Typography.Text type="secondary">{t('imIdp.callbackPending')}</Typography.Text>
        )}
      </Form.Item>
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: tokens.space[4] }}
        title={t('imIdp.trustedHostHint', { name, host: imTrustedHost(origin) })}
      />
      <Form.Item
        name={[P, 'qrLogin']}
        label={t('imIdp.qrLogin')}
        extra={t('imIdp.qrLoginHint', { name })}
        valuePropName="checked"
      >
        <Switch />
      </Form.Item>
      <Form.Item
        name={[P, 'inAppLogin']}
        label={t('imIdp.inAppLogin', { name })}
        extra={t('imIdp.inAppLoginHint', { name })}
        valuePropName="checked"
      >
        <Switch />
      </Form.Item>

      <Divider titlePlacement="start">{t('imIdp.accounts')}</Divider>
      <Form.Item name={[P, 'linkEmail']} valuePropName="checked" style={{ marginBottom: tokens.space[1] }}>
        <Checkbox>{t('imIdp.linkEmail')}</Checkbox>
      </Form.Item>
      <Form.Item
        name={[P, 'emailVerified']}
        valuePropName="checked"
        extra={t('imIdp.emailVerifiedHint')}
        style={{ marginBottom: tokens.space[1] }}
      >
        <Checkbox>{t('imIdp.emailVerified', { name })}</Checkbox>
      </Form.Item>
      <Form.Item name={[P, 'existingUsersOnly']} valuePropName="checked">
        <Checkbox>{t('imIdp.existingUsersOnly')}</Checkbox>
      </Form.Item>

      <Divider titlePlacement="start">{t('imIdp.messaging')}</Divider>
      <Form.Item
        name={[P, 'messaging']}
        label={t('imIdp.messagingEnabled', { name })}
        extra={t('imIdp.messagingHint', { name })}
        valuePropName="checked"
      >
        <Switch data-action="im-messaging" />
      </Form.Item>
      <Form.Item noStyle shouldUpdate>
        {({ getFieldValue }) =>
          getFieldValue([P, 'messaging']) === true && (
            <Form.Item name={[P, 'messageKinds']} label={t('imIdp.messageKinds')}>
              <Checkbox.Group
                options={(['approval', 'mention', 'automation', 'system'] as const).map((v) => ({
                  value: v,
                  label: t(`imIdp.messageKindNames.${v}`),
                }))}
              />
            </Form.Item>
          )
        }
      </Form.Item>

      <Divider titlePlacement="start">{t('imIdp.org')}</Divider>
      <Form.Item
        name={[P, 'syncEnabled']}
        label={t('imIdp.syncEnabled')}
        extra={t('imIdp.syncEnabledHint', { name })}
        valuePropName="checked"
      >
        <Switch />
      </Form.Item>
      <Form.Item noStyle shouldUpdate>
        {({ getFieldValue }) =>
          getFieldValue([P, 'syncEnabled']) === true && (
            <>
              <Form.Item name={[P, 'managerFrom']} label={t('oidcSync.managerFrom')}>
                <Select
                  options={(['explicit', 'deptLeader'] as const).map((v) => ({
                    value: v,
                    label: t(`oidcSync.managerFromName.${v}`),
                  }))}
                />
              </Form.Item>
              <Form.Item name={[P, 'handoverTo']} label={t('oidcSync.handoverTo')}>
                <Radio.Group
                  style={{ display: 'grid', gap: tokens.space[1] }}
                  options={(['none', 'manager'] as const).map((v) => ({
                    value: v,
                    label: t(`oidcSync.handoverToName.${v}`),
                  }))}
                />
              </Form.Item>
              <Row gutter={12}>
                <Col xs={24} sm={12}>
                  <Form.Item name={[P, 'schedule']} label={t('oidcSync.schedule')} extra={t('oidcSync.scheduleHint')}>
                    <Input />
                  </Form.Item>
                </Col>
                <Col xs={24} sm={12}>
                  <Form.Item name={[P, 'rootDepartment']} label={t('oidcSync.rootDepartment')}>
                    <Input />
                  </Form.Item>
                </Col>
              </Row>
            </>
          )
        }
      </Form.Item>
      <Typography.Paragraph type="secondary" style={{ marginBottom: 0 }}>
        {t('imIdp.verifyNote', { name })}
      </Typography.Paragraph>
    </div>
  )
}
