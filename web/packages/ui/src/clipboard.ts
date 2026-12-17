// 剪贴板复制的统一实现：优先异步 Clipboard API，受限环境降级到旧式 execCommand；SSR 或失败返回 false，不抛错。

/**
 * copyText：把文本复制到剪贴板。
 * 成功返回 true；SSR、浏览器不支持、无权限或旧式复制失败时返回 false（调用方据此给 "复制失败" 提示）。
 */
export async function copyText(text: string): Promise<boolean> {
  if (typeof navigator !== 'undefined' && typeof navigator.clipboard?.writeText === 'function') {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      // 非安全上下文或用户拒绝剪贴板权限：尝试旧式复制
    }
  }
  return legacyCopy(text)
}

/** legacyCopy：临时只读 textarea + document.execCommand('copy')；无 document / body 或执行失败返回 false。 */
function legacyCopy(text: string): boolean {
  if (typeof document === 'undefined' || typeof document.execCommand !== 'function' || !document.body) return false
  const ta = document.createElement('textarea')
  ta.value = text
  ta.setAttribute('readonly', '')
  ta.style.position = 'fixed'
  ta.style.top = '0'
  ta.style.left = '0'
  ta.style.opacity = '0'
  ta.style.pointerEvents = 'none'
  document.body.appendChild(ta)
  ta.select()
  try {
    return document.execCommand('copy')
  } catch {
    return false
  } finally {
    ta.remove()
  }
}
