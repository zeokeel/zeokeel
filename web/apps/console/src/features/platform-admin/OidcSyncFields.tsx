import { useTranslation } from '@zeokeel/i18n'
import { tokens } from '@zeokeel/ui'
import { Col, Divider, Form, Input, Radio, Row, Select, Switch } from 'antd'

const P = 'oidcSync'

/**
 * 企业微信 / 钉钉身份源（kind = oidc）的组织同步设置（字段在 Form 的 oidcSync.* 下，见 org.ts OidcSyncForm）：
 * 通讯录来源、企业 ID、同步范围与时间、直属上级来源、离职时的交接（第 9.4 节，ADR-076）。
 */
export function OidcSyncFields() {
  const { t } = useTranslation()
  return (
    <div data-zk="oidc-sync-fields">
      <Divider titlePlacement="start">{t('oidcSync.org')}</Divider>
      <Form.Item
        name={[P, 'syncEnabled']}
        label={t('oidcSync.syncEnabled')}
        extra={t('oidcSync.syncEnabledHint')}
        valuePropName="checked"
      >
        <Switch />
      </Form.Item>
      <Form.Item noStyle shouldUpdate>
        {({ getFieldValue }) =>
          getFieldValue([P, 'syncEnabled']) === true && (
            <>
              <Form.Item name={[P, 'provider']} label={t('oidcSync.provider')}>
                <Radio.Group
                  options={(['wecom', 'dingtalk'] as const).map((v) => ({
                    value: v,
                    label: t(`oidcSync.providerName.${v}`),
                  }))}
                />
              </Form.Item>
              {getFieldValue([P, 'provider']) === 'wecom' && (
                <Form.Item
                  name={[P, 'corpId']}
                  label={t('oidcSync.corpId')}
                  extra={t('oidcSync.corpIdHint')}
                  rules={[{ required: true, whitespace: true }]}
                >
                  <Input />
                </Form.Item>
              )}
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
    </div>
  )
}
