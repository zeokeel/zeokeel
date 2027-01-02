// 登录回跳与 URL 校验的共享纯函数（安全相关）：控制台、移动端与平台管理表单使用同一套白名单。

/**
 * safeNext：登录后只允许跳回站内路径，防止开放重定向（第 9.2.4、12.12.1 节）。
 * 只接受以单个 "/" 开头的相对路径：拒绝 "//host"（协议相对地址）、"/\host"（浏览器把反斜杠当斜杠）、
 * 绝对 URL 与 javascript: 等；不合法、为空或 null / undefined 时返回 "/"。
 */
export function safeNext(next: string | null | undefined): string {
  return typeof next === 'string' && next.startsWith('/') && !next.startsWith('//') && !next.startsWith('/\\')
    ? next
    : '/'
}

/** loginReturnTo：登录后回到的站内路径；returnTo 优先，兼容旧参数 next。 */
export function loginReturnTo(params: URLSearchParams): string {
  return safeNext(params.get('returnTo') ?? params.get('next'))
}

/** loginNext：loginReturnTo 的别名（移动端命名）。 */
export const loginNext = loginReturnTo

/**
 * isHttpUrl：是否为带主机名的绝对 http(s) URL（用 URL 解析，拒绝 javascript:、data:、ftp:、协议相对地址与非法地址）。
 * 控制台平台管理的模型地址、通知渠道地址与网页读取地址校验共用。
 */
export function isHttpUrl(s: string): boolean {
  try {
    const u = new URL(s)
    return (u.protocol === 'http:' || u.protocol === 'https:') && u.host !== ''
  } catch {
    return false
  }
}

/** httpUrl：isHttpUrl 的别名（平台管理表单中的历史命名）。 */
export const httpUrl = isHttpUrl

/** 去掉 URL 末尾的斜杠（线性扫描，避免 `\/+$` 正则在长串上回溯）。 */
export function trimTrailingSlashes(s: string): string {
  let end = s.length
  while (end > 0 && s.charCodeAt(end - 1) === 0x2f) end--
  return s.slice(0, end)
}
