import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, tokens } from '@zeokeel/ui'
import { Alert, Button, Drawer, Grid, Segmented, Space, Typography } from 'antd'
import { useState } from 'react'
import { idem, useAction } from '../../shared/useAction.ts'
import { McpAuthPanel } from './McpAuthPanel.tsx'
import { McpToolList } from './McpToolList.tsx'
import {
  addArgsFromConnect,
  type ConnectDraft,
  type ConnectResult,
  connectArgs,
  emptyConnectDraft,
  type WizardPhase,
  wizardPhase,
} from './mcpAuth.ts'
import { headersObject, type PersonalMcpServer, validUrl } from './myMcp.ts'
import { type RemoteFieldKey, RemoteMcpForm } from './RemoteMcpForm.tsx'
import { useStdioWizard } from './StdioMcpParts.tsx'
import { useMcpAuthWindow } from './useMcpAuthWindow.ts'

function wizardErrors(d: ConnectDraft): Partial<Record<RemoteFieldKey, string>> {
  const e: Partial<Record<RemoteFieldKey, string>> = {}
  if (!d.title.trim()) e.title = 'myMcp.err.title'
  if (!d.url.trim()) e.url = 'myMcp.err.url'
  else if (!validUrl(d.url)) e.url = 'myMcp.err.urlFormat'
  if (headersObject(d.headers) === null) e.headers = 'myMcp.err.headers'
  return e
}

/**
 * 添加自定义连接的向导（第 23.5.7.3 节 D，ADR-379）：只填名称和地址 → [连接] → 平台探测并分流：
 * 直接可用（看到工具 → 完成）/ 需要登录授权（去授权 → 新窗口 → 自动回来）/ 需要令牌 / 需要登记应用 / 连不上。
 * 高级选项（默认折叠）：传输方式、Client ID（与应用密钥）、其他请求头。供 "我的 MCP 连接" 页与连接器页复用。
 * 顶部可切换为 "在我的电脑环境里运行"（命令型连接，第 23.5.8 节，ADR-413）：填启动命令，平台装到工作区后按需启动。
 */
export function AddMcpWizard({
  open,
  allowed,
  preset,
  onClose,
  onAdded,
}: {
  open: boolean
  allowed: boolean
  /** 从推荐连接进入：名称与地址已填好（ADR-497）。 */
  preset?: { title: string; url: string }
  onClose: () => void
  onAdded: (s: PersonalMcpServer | undefined) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const screens = Grid.useBreakpoint()
  const { busy, run } = useAction()
  const [d, setD] = useState<ConnectDraft>(() =>
    preset ? { ...emptyConnectDraft(), title: preset.title, url: preset.url } : emptyConnectDraft(),
  )
  const [touched, setTouched] = useState(false)
  const [probing, setProbing] = useState(false)
  const [result, setResult] = useState<ConnectResult | null>(null)
  const [advanced, setAdvanced] = useState<string[]>([])
  const [showToken, setShowToken] = useState(false)
  const auth = useMcpAuthWindow()
  const [mode, setMode] = useState<'remote' | 'stdio'>('remote')
  const stdio = useStdioWizard({
    allowed,
    onAdded,
    onClose,
    onRemote: (url) => {
      setMode('remote')
      setD((x) => ({ ...x, url }))
    },
  })
  const phase: WizardPhase | 'form' = result ? wizardPhase(result) : 'form'
  const errs = wizardErrors(d)
  const show = (k: RemoteFieldKey) => (touched && errs[k] ? t(errs[k] as string) : undefined)
  const locked = phase === 'ready' || phase === 'authorize'
  const set = (patch: Partial<ConnectDraft>) => {
    setD((x) => ({ ...x, ...patch }))
    if (phase === 'unreachable') setResult(null)
  }

  const connect = async () => {
    setTouched(true)
    if (Object.keys(errs).length > 0) return
    await auth.cancel()
    setProbing(true)
    try {
      const r = await client.call<ConnectResult>('platform.federation.mine.connect', connectArgs(d), idem())
      setResult(r)
      const p = wizardPhase(r)
      if (p === 'needToken') setShowToken(true)
      if (p === 'needClientId') setAdvanced(['advanced'])
    } catch (e) {
      setResult({ result: 'unreachable', callbackUrl: result?.callbackUrl ?? '', error: errorText(t, e) })
    } finally {
      setProbing(false)
    }
  }
  const back = () => {
    void auth.cancel()
    setResult(null)
  }
  const close = () => {
    void auth.cancel()
    onClose()
  }
  const finishReady = () =>
    void run(async () => {
      const s = await client.call<PersonalMcpServer>('platform.federation.mine.add', addArgsFromConnect(d), idem())
      onAdded(s)
    })
  const startAuth = () => {
    if (result?.flowId && result.authorizeUrl) auth.begin({ flowId: result.flowId, authorizeUrl: result.authorizeUrl })
  }

  const footer = (() => {
    if (phase === 'ready') {
      return (
        <>
          <Button onClick={back}>{t('myMcp.wizard.back')}</Button>
          <Button type="primary" data-action="my-mcp-finish" loading={busy} onClick={finishReady}>
            {t('myMcp.wizard.done')}
          </Button>
        </>
      )
    }
    if (phase === 'authorize') {
      if (auth.state.phase === 'done') {
        return (
          <Button type="primary" data-action="my-mcp-finish" onClick={() => onAdded(auth.state.connection)}>
            {t('myMcp.wizard.done')}
          </Button>
        )
      }
      return <Button onClick={back}>{t('myMcp.wizard.back')}</Button>
    }
    return (
      <>
        <Button onClick={close}>{t('myMcp.cancel')}</Button>
        <Button
          type="primary"
          data-action="my-mcp-connect"
          loading={probing}
          disabled={!allowed}
          onClick={() => void connect()}
        >
          {phase === 'unreachable' ? t('myMcp.wizard.retry') : t('myMcp.wizard.connect')}
        </Button>
      </>
    )
  })()

  const isStdio = mode === 'stdio'
  const canSwitch = isStdio ? stdio.phase === 'form' : phase === 'form' || phase === 'unreachable'
  const modeSwitch = canSwitch && (
    <Segmented
      block={screens.md}
      data-zk="my-mcp-mode"
      value={mode}
      onChange={(v) => setMode(v as 'remote' | 'stdio')}
      options={[
        { value: 'remote', label: t('myMcp.stdio.modeRemote') },
        { value: 'stdio', label: t('myMcp.stdio.modeLocal') },
      ]}
    />
  )
  return (
    <Drawer
      open={open}
      onClose={close}
      title={t('myMcp.wizard.title')}
      size={screens.md ? 520 : '100%'}
      data-zk="my-mcp-wizard"
      data-mode={mode}
      data-phase={isStdio ? stdio.phase : phase}
      destroyOnHidden
      footer={
        <Space style={{ justifyContent: 'flex-end', width: '100%', flexWrap: 'wrap' }}>
          {isStdio ? stdio.footer : footer}
        </Space>
      }
    >
      {modeSwitch && <div style={{ marginBottom: tokens.space[3] }}>{modeSwitch}</div>}
      {isStdio ? (
        stdio.body
      ) : (
        <div style={{ display: 'grid', gap: tokens.space[3] }}>
          {phase === 'form' && <Typography.Text type="secondary">{t('myMcp.wizard.intro')}</Typography.Text>}
          <RemoteMcpForm
            d={d}
            set={set}
            show={show}
            disabled={locked || probing}
            phase={phase}
            result={result}
            showToken={showToken}
            onShowToken={() => setShowToken(true)}
            advanced={advanced}
            onAdvanced={setAdvanced}
            onSubmit={() => void connect()}
          />

          {phase === 'unreachable' && (
            <Alert
              data-zk="my-mcp-unreachable"
              type="error"
              showIcon
              title={t('myMcp.wizard.unreachableTitle')}
              description={result?.error}
            />
          )}
          {phase === 'ready' && result && (
            <Alert
              data-zk="my-mcp-ready"
              type="success"
              showIcon
              title={t('myMcp.wizard.readyTitle', { count: result.toolCount ?? 0 })}
              description={<McpToolList tools={result.tools ?? []} />}
            />
          )}
          {phase === 'authorize' &&
            (auth.state.phase === 'idle' ? (
              <Alert
                data-zk="my-mcp-need-auth"
                type="info"
                showIcon
                title={t('myMcp.wizard.needAuthTitle')}
                description={t('myMcp.wizard.needAuthDesc')}
                action={
                  <Button type="primary" data-action="my-mcp-authorize" onClick={startAuth}>
                    {t('myMcp.wizard.goAuthorize')}
                  </Button>
                }
              />
            ) : (
              <McpAuthPanel
                state={auth.state}
                onReopen={auth.reopen}
                onRestart={() => void connect()}
                onCancel={back}
              />
            ))}
        </div>
      )}
    </Drawer>
  )
}
