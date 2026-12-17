// 工作日志显示（第 21.14 节，U7，ADR-367）：每行 "HH:MM 目标 → 回答摘要"。ADR-367 之前写入的日志里回答是 Markdown 原文
// （已被压成一行），显示时去掉标题、表格、粗体、代码与链接记号，只留文字。新写入的日志在服务端已经是纯文字。

/** 把一行（或多行）工作日志里的 Markdown 记号去掉；普通文字不变。 */
export function worklogPlainText(content: string): string {
  return content
    .split('\n')
    .map((line) =>
      line
        .replace(/```|~~~/g, '')
        .replace(/!?\[([^\]]+)\]\([^)]*\)/g, '$1')
        .replace(/(^|\s)#{1,6}\s+/g, '$1')
        .replace(/:?-{3,}:?/g, '')
        .replace(/\*\*|__|~~/g, '')
        .replace(/`+/g, '')
        .replace(/\s*\|\s*/g, ' ')
        .replace(/ {2,}/g, ' ')
        .trim(),
    )
    .join('\n')
}
