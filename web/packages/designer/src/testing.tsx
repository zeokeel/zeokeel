// 测试辅助：在 i18n（含设计器文案）与 antd App 中服务端渲染。
import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import { designerMessages } from './messages.ts'

export async function render(node: ReactNode, lng: 'zh-CN' | 'en-US' = 'zh-CN'): Promise<string> {
  const i18n = await createI18n(lng)
  for (const l of ['zh-CN', 'en-US'] as const)
    i18n.addResourceBundle(l, 'translation', designerMessages[l], true, false)
  return renderToString(
    <I18nextProvider i18n={i18n}>
      <App>{node}</App>
    </I18nextProvider>,
  )
}
