// 移动端站点 "问助理" 与对话上传的纯逻辑（第 21.3.7 节、ADR-263）。

/** 与桌面抽屉 context 同结构（第 21.3.5 节）。 */
export interface AskContext {
  app: string
  object?: string
  view?: string
  recordId?: string
}

/** 由站点路径（basename /m 之后）推出页面上下文：/a|t/<app>[/objects/<object>[/<id>[/edit]]]、/a|t/<app>/views/<view>。 */
export function siteAskContext(pathname: string): AskContext | undefined {
  const m = /^\/[at]\/([^/]+)(?:\/(.*))?$/.exec(pathname)
  if (!m?.[1]) return undefined
  const app = decodeURIComponent(m[1])
  const rest = (m[2] ?? '').split('/').filter(Boolean).map(decodeURIComponent)
  if (rest[0] === 'objects' && rest[1]) {
    const id = rest[2]
    return id && id !== 'new' ? { app, object: rest[1], recordId: id } : { app, object: rest[1] }
  }
  if (rest[0] === 'views' && rest[1]) return { app, view: rest[1] }
  return { app }
}

/** 弹层发送后进入新对话：文字 + 上下文 + send=1（新对话页自动发送一次，发送后地址换成对话地址）。 */
export function askHref(text: string, ctx: AskContext | undefined): string {
  const p = new URLSearchParams({ q: text })
  if (ctx) {
    p.set('app', ctx.app)
    if (ctx.object) p.set('object', ctx.object)
    if (ctx.view) p.set('view', ctx.view)
    if (ctx.recordId) p.set('record', ctx.recordId)
  }
  p.set('send', '1')
  return `/assistant/new?${p.toString()}`
}

/** 新对话页从地址还原：文字、上下文、是否自动发送。 */
export function askFromSearch(s: URLSearchParams): { text: string; context: AskContext | undefined; send: boolean } {
  const app = s.get('app')
  let context: AskContext | undefined
  if (app) {
    context = { app }
    const object = s.get('object')
    const view = s.get('view')
    const record = s.get('record')
    if (object) context.object = object
    if (view) context.view = view
    if (record) context.recordId = record
  }
  return { text: s.get('q') ?? '', context, send: s.get('send') === '1' }
}

/** "关于：…" 的文字：应用 · 对象（或视图）· 当前记录。 */
export function aboutText(
  ctx: AskContext,
  names: { app?: string | undefined; object?: string | undefined; view?: string | undefined },
  recordLabel: string,
): string {
  const parts = [names.app || ctx.app]
  if (ctx.object) parts.push(names.object || ctx.object)
  else if (ctx.view && names.view) parts.push(names.view)
  if (ctx.recordId) parts.push(recordLabel)
  return parts.join(' · ')
}

export function bytesToBase64(bytes: Uint8Array): string {
  let bin = ''
  const chunk = 0x8000
  for (let i = 0; i < bytes.length; i += chunk) bin += String.fromCharCode(...bytes.subarray(i, i + chunk))
  return btoa(bin)
}
