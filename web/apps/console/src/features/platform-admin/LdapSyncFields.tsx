import { useTranslation } from '@zeokeel/i18n'
import { tokens } from '@zeokeel/ui'
import { Button, Col, Divider, Form, Input, InputNumber, Radio, Row, Select, Space, Switch, Typography } from 'antd'
import { CaCertField, LinkRuleFields } from './OidcIdpFields.tsx'

const P = 'ldap'

/**
 * LDAP 身份源的结构化表单（字段在 Form 的 ldap.* 下，见 org.ts LdapForm）：目录连接、属性映射与组织同步
 * （部门来源、直属上级、岗位、离职时的交接；ADR-078）。
 */
export function LdapSyncFields() {
  const { t } = useTranslation()
  const text = (k: string, label: string, extra?: string, required = false) => (
    <Form.Item
      name={[P, k]}
      label={label}
      {...(extra ? { extra } : {})}
      {...(required ? { rules: [{ required: true, whitespace: true }] } : {})}
    >
      <Input />
    </Form.Item>
  )
  return (
    <div data-zk="ldap-fields">
      <Divider titlePlacement="start">{t('ldapSync.connection')}</Divider>
      {text('url', t('ldapSync.url'), t('ldapSync.urlHint'), true)}
      <Form.Item name={[P, 'startTls']} label={t('ldapSync.startTls')} valuePropName="checked">
        <Switch />
      </Form.Item>
      {text('bindDn', t('ldapSync.bindDn'))}
      {text('baseDn', t('ldapSync.baseDn'), undefined, true)}
      {text('userFilter', t('ldapSync.userFilter'), t('ldapSync.userFilterHint'))}
      <CaCertField prefix={P} />
      <LinkRuleFields prefix={P} emailVerified />
      <Divider titlePlacement="start">{t('ldapSync.mapping')}</Divider>
      <Typography.Paragraph type="secondary">{t('ldapSync.mappingHint')}</Typography.Paragraph>
      <Row gutter={12}>
        {(
          [
            ['subjectAttr', 'entryUUID'],
            ['usernameAttr', 'uid'],
            ['emailAttr', 'mail'],
            ['nameAttr', 'displayName'],
            ['managerAttr', 'manager'],
            ['titleAttr', 'title'],
          ] as const
        ).map(([k, ph]) => (
          <Col key={k} xs={24} sm={12}>
            <Form.Item name={[P, k]} label={t(`ldapSync.${k}`)}>
              <Input placeholder={ph} />
            </Form.Item>
          </Col>
        ))}
        <Col xs={24}>
          <Form.Item
            name={[P, 'disabledAttr']}
            label={t('ldapSync.disabledAttr')}
            extra={t('ldapSync.disabledAttrHint')}
          >
            <Input />
          </Form.Item>
        </Col>
      </Row>
      <Divider titlePlacement="start">{t('ldapSync.org')}</Divider>
      <Form.Item
        name={[P, 'syncEnabled']}
        label={t('ldapSync.syncEnabled')}
        extra={t('ldapSync.syncEnabledHint')}
        valuePropName="checked"
      >
        <Switch />
      </Form.Item>
      <Form.Item noStyle shouldUpdate>
        {({ getFieldValue }) => {
          const syncEnabled = getFieldValue([P, 'syncEnabled']) === true
          const departmentFrom = getFieldValue([P, 'departmentFrom']) as string | undefined
          return (
            syncEnabled && (
              <>
                <Form.Item name={[P, 'departmentFrom']} label={t('ldapSync.departmentFrom')}>
                  <Radio.Group
                    options={(['ou', 'attribute', 'group'] as const).map((v) => ({
                      value: v,
                      label: t(`ldapSync.departmentFromName.${v}`),
                    }))}
                  />
                </Form.Item>
                {departmentFrom === 'attribute' && (
                  <Form.Item name={[P, 'departmentAttr']} label={t('ldapSync.departmentAttr')}>
                    <Input placeholder="department" />
                  </Form.Item>
                )}
                {departmentFrom !== 'attribute' && (
                  <Form.Item
                    name={[P, 'leaderAttr']}
                    label={t('ldapSync.leaderAttr')}
                    extra={t('ldapSync.leaderAttrHint')}
                  >
                    <Input placeholder="managedBy" />
                  </Form.Item>
                )}
                {text('syncUserFilter', t('ldapSync.syncUserFilter'), t('ldapSync.syncUserFilterHint'))}
                {departmentFrom === 'group' &&
                  text('groupFilter', t('ldapSync.groupFilter'), t('ldapSync.groupFilterHint'), true)}
                <Form.Item name={[P, 'managerFrom']} label={t('ldapSync.managerFrom')}>
                  <Select
                    options={(['explicit', 'deptLeader'] as const).map((v) => ({
                      value: v,
                      label: t(`ldapSync.managerFromName.${v}`),
                    }))}
                  />
                </Form.Item>
                <Form.Item name={[P, 'handoverTo']} label={t('ldapSync.handoverTo')}>
                  <Radio.Group
                    style={{ display: 'grid', gap: tokens.space[1] }}
                    options={(['none', 'manager'] as const).map((v) => ({
                      value: v,
                      label: t(`ldapSync.handoverToName.${v}`),
                    }))}
                  />
                </Form.Item>
                <Row gutter={12}>
                  <Col xs={24} sm={12}>
                    {text('schedule', t('ldapSync.schedule'), t('ldapSync.scheduleHint'))}
                  </Col>
                  <Col xs={24} sm={12}>
                    <Form.Item name={[P, 'pageSize']} label={t('ldapSync.pageSize')} extra={t('ldapSync.pageSizeHint')}>
                      <InputNumber min={1} max={5000} precision={0} placeholder="500" />
                    </Form.Item>
                  </Col>
                </Row>
                {text('rootDepartment', t('ldapSync.rootDepartment'))}
                <PositionMapFields />
              </>
            )
          )
        }}
      </Form.Item>
    </div>
  )
}

/** 职务 → 岗位编码的对照表（config.positionMap，ADR-079）：配置后同步按对照表设置人员岗位。 */
function PositionMapFields() {
  const { t } = useTranslation()
  return (
    <Form.Item label={t('ldapSync.positionMap')} extra={t('ldapSync.positionMapHint')}>
      <Form.List name={[P, 'positionMap']}>
        {(fields, { add, remove }) => (
          <div data-zk="ldap-position-map">
            {fields.map((f) => (
              <Space key={f.key} align="baseline" style={{ display: 'flex' }}>
                <Form.Item name={[f.name, 'title']} rules={[{ required: true, whitespace: true }]}>
                  <Input placeholder={t('ldapSync.positionMapTitle')} aria-label={t('ldapSync.positionMapTitle')} />
                </Form.Item>
                <Form.Item
                  name={[f.name, 'code']}
                  rules={[
                    { required: true, whitespace: true },
                    { pattern: /^\s*[A-Za-z0-9_.-]{1,64}\s*$/, message: t('ldapSync.positionMapCodeRule') },
                  ]}
                >
                  <Input placeholder={t('ldapSync.positionMapCode')} aria-label={t('ldapSync.positionMapCode')} />
                </Form.Item>
                <Button type="link" danger onClick={() => remove(f.name)}>
                  {t('ldapSync.positionMapRemove')}
                </Button>
              </Space>
            ))}
            <Button type="dashed" onClick={() => add({ title: '', code: '' })} data-action="add-position-map">
              {t('ldapSync.positionMapAdd')}
            </Button>
          </div>
        )}
      </Form.List>
    </Form.Item>
  )
}
