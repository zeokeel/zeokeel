// 运行时环境查询的共享纯函数（SSR 安全）：当前时区与 "减少动效" 偏好。

/** getTimeZone：当前运行时区（IANA 名，如 Asia/Shanghai）；Intl 不可用或返回空时回退 "UTC"。 */
export function getTimeZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  } catch {
    return 'UTC'
  }
}

/** prefersReducedMotion：用户是否开启了 "减少动效"；服务端渲染或不支持 matchMedia 的环境返回 false。 */
export function prefersReducedMotion(): boolean {
  return typeof matchMedia === 'function' && matchMedia('(prefers-reduced-motion: reduce)').matches
}
