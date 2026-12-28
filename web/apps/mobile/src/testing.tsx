import { I18nextProvider } from '@zeokeel/i18n'
import { type PickerSource, PickerSourceProvider } from '@zeokeel/ui'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import { MemoryRouter } from 'react-router'
import { createMobileI18n } from './pwa/i18n.ts'

export const fakePicker: PickerSource = {
  search: async () => [],
  resolve: async (_k, ids) => ids.map((id) => ({ value: id, label: `名-${id}` })),
  upload: async (_t, f) => ({ id: 'f1', name: f.name }),
}

/** 测试用：在 i18n、路由与选择器上下文中渲染为 HTML。 */
export async function renderHtml(node: ReactNode, lng = 'zh-CN', path = '/'): Promise<string> {
  const i18n = await createMobileI18n(lng)
  return renderToString(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter initialEntries={[path]}>
        <PickerSourceProvider source={fakePicker}>{node}</PickerSourceProvider>
      </MemoryRouter>
    </I18nextProvider>,
  )
}
