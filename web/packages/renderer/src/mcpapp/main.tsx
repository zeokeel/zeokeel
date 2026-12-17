// MCP Apps 独立页面入口（第 12.8 节）：vite.mcpapp.config.ts 打包为单个 IIFE 脚本，由服务端内联进 ui:// 资源的 HTML。
import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import { Alert, App, ConfigProvider, theme } from 'antd'
import { createRoot } from 'react-dom/client'
import { createMcpAppBridge, type InitializeResult, windowTransport } from './bridge.ts'
import { CONFIG_ELEMENT_ID, type McpAppConfig, parseMcpAppConfig } from './config.ts'
import { McpApp } from './McpApp.tsx'
import { addMcpAppMessages } from './messages.ts'
import { bufferHostEvents } from './state.ts'

async function main() {
  const rootEl = document.getElementById('root')
  if (!rootEl) return
  const bridge = createMcpAppBridge(windowTransport())
  const buffer = bufferHostEvents(bridge)
  let init: InitializeResult = {}
  try {
    init = await bridge.connect({ name: 'zeokeel', version: '1' })
  } catch {
    // 宿主不支持握手时仍显示页面
  }
  const locale = init.hostContext?.locale?.toLowerCase().startsWith('en') ? 'en-US' : 'zh-CN'
  const i18n = await createI18n(locale)
  addMcpAppMessages(i18n)
  let config: McpAppConfig | undefined
  try {
    config = parseMcpAppConfig(document.getElementById(CONFIG_ELEMENT_ID)?.textContent ?? '')
  } catch {
    config = undefined
  }
  const dark = init.hostContext?.theme === 'dark'
  createRoot(rootEl).render(
    <I18nextProvider i18n={i18n}>
      <ConfigProvider theme={{ algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm }}>
        <App>
          {config ? (
            <McpApp config={config} bridge={bridge} pending={buffer.drain} />
          ) : (
            <Alert type="error" showIcon title={i18n.t('mcpApp.invalidConfig')} />
          )}
        </App>
      </ConfigProvider>
    </I18nextProvider>,
  )
  // 内容高度变化时通知宿主调整 iframe 大小
  const report = () => bridge.notifySize(document.documentElement.scrollWidth, document.documentElement.scrollHeight)
  new ResizeObserver(report).observe(document.body)
}

void main()
