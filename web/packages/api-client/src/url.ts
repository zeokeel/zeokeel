/** 去掉 URL 末尾的斜杠（线性扫描，避免 `\/+$` 正则在长串上回溯）。 */
export function trimTrailingSlashes(s: string): string {
  let end = s.length
  while (end > 0 && s.charCodeAt(end - 1) === 0x2f) end--
  return s.slice(0, end)
}
