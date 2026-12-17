import type { Widen } from './widen.ts'

// 流式呈现（第 21.3.4.2 节，ADR-323～325）的文案：思考态、思考过程、已停止、回到底部、停止按钮与输入框提示。
// 桌面工作台、应用内 "问助理" 与手机端共用。

export const assistantStreamZhCN = {
  assistantStream: {
    thinking: '正在思考…',
    composing: '正在整理结果…',
    elapsed: '已用 {{count}} 秒',
    thinkingRunning: '思考中…',
    thinkingDone: '已思考 {{count}} 秒',
    thinkingDoneShort: '已思考',
    thinkingTruncated: '（思考过程较长，已省略后续部分）',
    thinkingToggle: '展开或收起思考过程',
    stopped: '已停止',
    stop: '停止',
    stopTitle: '停止生成（Esc）',
    stopWaitingTitle: '放弃这件事（助理不再等你处理）',
    stopping: '正在停止…',
    stopFailed: '没能停止，请稍后再试',
    toBottom: '回到底部',
    newContent: '有新内容',
    placeholder: '交代一件事…',
    placeholderTouch: '交代一件事',
    keyHint: 'Enter 发送 · Shift + Enter 换行',
  },
}

export const assistantStreamEnUS: Widen<typeof assistantStreamZhCN> = {
  assistantStream: {
    thinking: 'Thinking…',
    composing: 'Putting the results together…',
    elapsed: '{{count}}s',
    thinkingRunning: 'Thinking…',
    thinkingDone: 'Thought for {{count}}s',
    thinkingDoneShort: 'Thought',
    thinkingTruncated: '(Long reasoning; the rest is omitted)',
    thinkingToggle: 'Show or hide reasoning',
    stopped: 'Stopped',
    stop: 'Stop',
    stopTitle: 'Stop generating (Esc)',
    stopWaitingTitle: 'Drop this task (stop waiting for you)',
    stopping: 'Stopping…',
    stopFailed: 'Could not stop. Please try again.',
    toBottom: 'Back to bottom',
    newContent: 'New messages',
    placeholder: 'Ask for something…',
    placeholderTouch: 'Ask for something',
    keyHint: 'Enter to send · Shift + Enter for a new line',
  },
}
