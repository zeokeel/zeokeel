import { useTranslation } from '@zeokeel/i18n'

export { idem } from '@zeokeel/api-client'

import { errorText } from '@zeokeel/ui'
import { App } from 'antd'
import { useState } from 'react'

/** 执行一次操作：期间 busy 为 true，出错时用 message 显示错误（经 errorText 归类；428 已由 api-client 打开确认对话框）。 */
export function useAction() {
  const { message } = App.useApp()
  const { t } = useTranslation()
  const [busy, setBusy] = useState(false)
  const run = async (fn: () => Promise<void>): Promise<boolean> => {
    setBusy(true)
    try {
      await fn()
      return true
    } catch (e) {
      // 平台缺陷显示统一文案与编号，不显示原始消息（ADR-041）
      void message.error(errorText(t, e))
      return false
    } finally {
      setBusy(false)
    }
  }
  return { busy, run, message }
}
