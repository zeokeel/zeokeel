// 个人助理对话归约（控制台工作台与移动端共用，ADR-208）：任务事件（platform.agent.task.events）→ 对话条目；
// 会话重建（platform.assistant.conversation.get + 事件快照）；SSE 断线以 since 重连。
// 按职责拆分到 assistantThreadTask/Tool/Questions/State/Hydrate/Follow 等模块，本文件保留原有导出路径以兼容既有 import。
// 本文件只产出业务数据与 i18n 键，不含界面文案（界面经各端 i18n 渲染）。

export {
  FORM_DECLINED,
  formAnswerSummary,
  formDeclined,
  parseThreadChart,
  parseThreadForm,
  type ThreadChart,
  type ThreadChartKind,
  type ThreadChartMetric,
  type ThreadForm,
} from './assistantThreadCards.ts'
export type { CommandSummary } from './assistantThreadCommand.ts'
export type { ThreadFileHit, ThreadFileInfo, ThreadFileOp } from './assistantThreadFile.ts'
export { type FileToolTitleKey, fileToolTitle } from './assistantThreadFile.ts'
export * from './assistantThreadFollow.ts'
export * from './assistantThreadHydrate.ts'
export {
  type ConnectorStepNotice,
  connectorStepNotices,
  type ThreadConnectorInfo,
  type ThreadReauthInfo,
} from './assistantThreadMcp.ts'
export * from './assistantThreadProcess.ts'
export * from './assistantThreadQuestions.ts'
export * from './assistantThreadState.ts'
export * from './assistantThreadSteps.ts'
export {
  isNearBottom,
  nextRevealLength,
  runningTaskIds,
  STICK_THRESHOLD_PX,
  stoppableTaskIds,
  streamPhase,
} from './assistantThreadStream.ts'
export * from './assistantThreadTask.ts'
export * from './assistantThreadTool.ts'
export type { ThreadWebInfo, ThreadWebSource } from './assistantThreadWeb.ts'
