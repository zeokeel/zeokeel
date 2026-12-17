import { I18nextProvider } from '@zeokeel/i18n'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import { MemoryRouter } from 'react-router'
import { createConsoleI18n } from './i18n.ts'

/** 测试用：在 i18n（含各功能文案）与路由上下文中渲染为 HTML。 */
export async function renderHtml(node: ReactNode, lng = 'zh-CN', path = '/'): Promise<string> {
  const i18n = await createConsoleI18n(lng)
  return renderToString(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter initialEntries={[path]}>{node}</MemoryRouter>
    </I18nextProvider>,
  )
}
