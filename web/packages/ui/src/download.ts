// 浏览器端文件下载（不经服务端）：Blob / 文本 → 临时对象 URL 触发 <a download>；SSR 或缺少 API 时安全跳过。

function canDownload(): boolean {
  return (
    typeof document !== 'undefined' &&
    typeof URL !== 'undefined' &&
    typeof URL.createObjectURL === 'function' &&
    !!document.body
  )
}

/** downloadBlob：把 Blob 保存为文件（仅浏览器；SSR / 测试环境无 document 时安全跳过）。 */
export function downloadBlob(name: string, blob: Blob): void {
  if (!canDownload()) return
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.style.display = 'none'
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 0)
}

/** downloadText：把文本保存为文件（缺省 text/plain;charset=utf-8）。 */
export function downloadText(name: string, text: string, mime = 'text/plain;charset=utf-8'): void {
  downloadBlob(name, new Blob([text], { type: mime }))
}
