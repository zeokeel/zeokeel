// 测试辅助：在 i18n、PickerSource、antd App 环境中服务端渲染。
import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import { type PickerSource, PickerSourceProvider } from '@zeokeel/ui'
import { App } from 'antd'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'

const source: PickerSource = {
  search: async () => [],
  resolve: async () => [],
  upload: async () => ({ id: 'f', name: 'f' }),
}

export async function render(node: ReactNode): Promise<string> {
  const i18n = await createI18n('zh-CN')
  return renderToString(
    <I18nextProvider i18n={i18n}>
      <PickerSourceProvider source={source}>
        <App>{node}</App>
      </PickerSourceProvider>
    </I18nextProvider>,
  )
}
