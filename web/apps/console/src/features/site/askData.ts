type T = (key: string, opts: { object: string }) => string

/** 空对话时的示例问题（第 14.10 节）：按本应用前两个对象的显示名生成 3 个；没有对象时用 "记录"。 */
export function dataExamples(t: T, objectTitles: readonly string[]): string[] {
  const first = objectTitles[0] ?? t('site.ask.genericObject', { object: '' })
  const second = objectTitles[1] ?? first
  return [
    t('site.ask.examples.count', { object: first }),
    t('site.ask.examples.recent', { object: first }),
    t('site.ask.examples.trend', { object: second }),
  ]
}
