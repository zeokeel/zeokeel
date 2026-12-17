/** 发送 HTTP 请求的函数。默认实现是浏览器 fetch；测试中注入替身。 */
export type Transport = (url: string, init: RequestInit) => Promise<Response>

/** 唯一允许直接使用 fetch 的位置（规格第 2.6 节，Biome 规则对本文件豁免）。 */
export const defaultTransport: Transport = (url, init) => fetch(url, init)
