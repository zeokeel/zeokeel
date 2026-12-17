import { AssistantLauncher } from '../features/assistant/AssistantLauncher.tsx'
import { useCapabilities } from '../features/useNav.ts'

/** 应用框架右下角的 AI 助手入口：仅当 <app>.assistant.chat 可调用时显示（第 14 章）。 */
export function AssistantSlot({ app }: { app: string }) {
  const caps = useCapabilities(app)
  if (!caps?.has(`${app}.assistant.chat`)) return null
  return <AssistantLauncher app={app} />
}
