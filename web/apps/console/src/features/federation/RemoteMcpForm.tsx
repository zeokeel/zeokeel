import { DeleteOutlined, PlusOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { tokens } from '@zeokeel/ui'
import { Alert, Button, Collapse, Form, Input, Radio, Space, Typography } from 'antd'
import { useId } from 'react'
import type { ConnectDraft, ConnectResult, WizardPhase } from './mcpAuth.ts'

export type RemoteFieldKey = 'title' | 'url' | 'headers'

/**
 * 添加自定义连接（网络地址方式）的表单：名称、地址；需要时的访问令牌；高级选项（传输方式、Client ID 与密钥、回调地址、请求头）。
 * 从 AddMcpWizard 拆出，便于单独测试字段与标题的关联（r7 遗留 1）。
 */
export function RemoteMcpForm({
  d,
  set,
  show,
  disabled,
  phase,
  result,
  showToken,
  onShowToken,
  advanced,
  onAdvanced,
  onSubmit,
}: {
  d: ConnectDraft
  set: (patch: Partial<ConnectDraft>) => void
  /** 字段错误（已翻译）；没有错误时 undefined。 */
  show: (k: RemoteFieldKey) => string | undefined
  disabled: boolean
  phase: WizardPhase | 'form'
  result: ConnectResult | null
  showToken: boolean
  onShowToken: () => void
  advanced: string[]
  onAdvanced: (keys: string[]) => void
  onSubmit: () => void
}) {
  const { t } = useTranslation()
  const uid = useId()
  // 字段标题与输入框关联（label for / id），读屏软件能读出字段名（r7 遗留 1）
  const fid = (k: string) => `${uid}-${k}`
  const rows = d.headers.length > 0 ? d.headers : [{ name: '', value: '' }]
  return (
    <Form layout="vertical" requiredMark="optional" disabled={disabled} onFinish={onSubmit}>
      <Form.Item
        label={t('myMcp.field.title')}
        htmlFor={fid('title')}
        required
        validateStatus={show('title') ? 'error' : ''}
        help={show('title')}
      >
        <Input
          id={fid('title')}
          data-field="title"
          value={d.title}
          maxLength={100}
          placeholder={t('myMcp.field.titlePh')}
          onChange={(e) => set({ title: e.target.value })}
        />
      </Form.Item>
      <Form.Item
        label={t('myMcp.field.url')}
        htmlFor={fid('url')}
        required
        validateStatus={show('url') ? 'error' : ''}
        help={show('url')}
        extra={t('myMcp.field.urlHelp')}
      >
        <Input
          id={fid('url')}
          data-field="url"
          value={d.url}
          placeholder="https://mcp.example.com/mcp"
          onChange={(e) => set({ url: e.target.value })}
        />
      </Form.Item>
      {phase === 'needToken' && (
        <Alert
          data-zk="my-mcp-need-token"
          type="info"
          showIcon
          style={{ marginBottom: tokens.space[3] }}
          title={t('myMcp.wizard.needTokenTitle')}
          description={result?.error ?? t('myMcp.wizard.needTokenDesc')}
        />
      )}
      {phase === 'needClientId' && (
        <Alert
          data-zk="my-mcp-need-client"
          type="warning"
          showIcon
          style={{ marginBottom: tokens.space[3] }}
          title={t('myMcp.wizard.needClientIdTitle')}
          description={
            <>
              <div>{result?.error ?? t('myMcp.wizard.needClientIdDesc')}</div>
              {!showToken && (
                <Button
                  type="link"
                  size="small"
                  style={{ padding: 0 }}
                  data-action="my-mcp-use-token"
                  onClick={onShowToken}
                >
                  {t('myMcp.wizard.useTokenInstead')}
                </Button>
              )}
            </>
          }
        />
      )}
      {showToken && (
        <Form.Item label={t('myMcp.field.token')} htmlFor={fid('token')} extra={t('myMcp.field.tokenHelp')}>
          <Input.Password
            id={fid('token')}
            data-field="token"
            autoComplete="new-password"
            value={d.token}
            onChange={(e) => set({ token: e.target.value })}
          />
        </Form.Item>
      )}
      <Collapse
        ghost
        size="small"
        activeKey={advanced}
        onChange={(k) => onAdvanced(Array.isArray(k) ? k : [k])}
        data-zk="my-mcp-advanced"
        items={[
          {
            key: 'advanced',
            label: t('myMcp.wizard.advanced'),
            forceRender: true,
            children: (
              <>
                <Typography.Paragraph type="secondary" style={{ fontSize: tokens.font.size.xs }}>
                  {t('myMcp.wizard.advancedHint')}
                </Typography.Paragraph>
                <Form.Item
                  label={<span id={fid('transport-label')}>{t('myMcp.field.transport')}</span>}
                  htmlFor={fid('transport')}
                  extra={t('myMcp.field.transportHelp')}
                >
                  <Radio.Group
                    id={fid('transport')}
                    role="radiogroup"
                    aria-labelledby={fid('transport-label')}
                    data-field="transport"
                    value={d.transport}
                    onChange={(e) => set({ transport: e.target.value })}
                    options={[
                      { value: 'streamable', label: t('myMcp.transport.streamable') },
                      { value: 'sse', label: t('myMcp.transport.sse') },
                    ]}
                  />
                </Form.Item>
                <Form.Item
                  label={t('myMcp.wizard.clientId')}
                  htmlFor={fid('clientId')}
                  extra={t('myMcp.wizard.clientIdHelp')}
                >
                  <Input
                    id={fid('clientId')}
                    data-field="clientId"
                    value={d.clientId}
                    maxLength={500}
                    onChange={(e) => set({ clientId: e.target.value })}
                  />
                </Form.Item>
                {d.clientId.trim() !== '' && (
                  <Form.Item label={t('myMcp.wizard.clientSecret')} htmlFor={fid('clientSecret')}>
                    <Input.Password
                      id={fid('clientSecret')}
                      data-field="clientSecret"
                      autoComplete="new-password"
                      value={d.clientSecret}
                      onChange={(e) => set({ clientSecret: e.target.value })}
                    />
                  </Form.Item>
                )}
                {result?.callbackUrl && (
                  <Form.Item
                    label={t('myMcp.wizard.callbackUrl')}
                    htmlFor={fid('callbackUrl')}
                    extra={t('myMcp.wizard.callbackUrlHelp')}
                  >
                    <Typography.Text
                      code
                      copyable
                      id={fid('callbackUrl')}
                      data-zk="my-mcp-callback-url"
                      style={{ wordBreak: 'break-all' }}
                    >
                      {result.callbackUrl}
                    </Typography.Text>
                  </Form.Item>
                )}
                <Form.Item
                  label={t('myMcp.field.headers')}
                  htmlFor={fid('header-name-0')}
                  validateStatus={show('headers') ? 'error' : ''}
                  help={show('headers')}
                  extra={t('myMcp.field.headersHelp')}
                >
                  <div style={{ display: 'grid', gap: tokens.space[2] }}>
                    {rows.map((r, i) => (
                      // biome-ignore lint/suspicious/noArrayIndexKey: 键值行无稳定 ID
                      <Space.Compact key={i} style={{ width: '100%' }}>
                        <Input
                          id={fid(`header-name-${i}`)}
                          aria-label={`${t('myMcp.headerName')} ${i + 1}`}
                          data-field={`header-name-${i}`}
                          style={{ width: '40%' }}
                          placeholder={t('myMcp.headerName')}
                          value={r.name}
                          onChange={(e) => {
                            const next = rows.slice()
                            next[i] = { ...r, name: e.target.value }
                            set({ headers: next })
                          }}
                        />
                        <Input.Password
                          id={fid(`header-value-${i}`)}
                          aria-label={`${t('myMcp.headerValue')} ${i + 1}`}
                          data-field={`header-value-${i}`}
                          autoComplete="new-password"
                          placeholder={t('myMcp.headerValue')}
                          value={r.value}
                          onChange={(e) => {
                            const next = rows.slice()
                            next[i] = { ...r, value: e.target.value }
                            set({ headers: next })
                          }}
                        />
                        <Button
                          aria-label={t('myMcp.headerRemove')}
                          icon={<DeleteOutlined />}
                          onClick={() => set({ headers: rows.filter((_, j) => j !== i) })}
                        />
                      </Space.Compact>
                    ))}
                    <Button
                      size="small"
                      icon={<PlusOutlined />}
                      style={{ justifySelf: 'start' }}
                      onClick={() => set({ headers: [...rows, { name: '', value: '' }] })}
                    >
                      {t('myMcp.headerAdd')}
                    </Button>
                  </div>
                </Form.Item>
              </>
            ),
          },
        ]}
      />
    </Form>
  )
}
