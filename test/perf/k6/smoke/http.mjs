// k6/http 桩：按路径路由到内存中的假服务端（globalThis.__fake），返回 k6 Response 形状的对象。
export const requests = [];
function response(status, body, cookies) {
  const text = typeof body === 'string' ? body : JSON.stringify(body);
  return {
    status,
    body: text,
    cookies: cookies || {},
    json(path) {
      const v = JSON.parse(text);
      return path ? path.split('.').reduce((o, k) => (o == null ? undefined : o[k]), v) : v;
    },
  };
}
function handle(method, url, body, params) {
  const p = params || {};
  requests.push({ method, url, body, headers: p.headers || {}, tags: p.tags || {} });
  if (p.tags && p.tags.cap === undefined) throw new Error(`请求 ${url} 缺少 cap 标签`);
  const [status, out, cookies] = globalThis.__fake(method, new URL(url), body ? JSON.parse(body) : null, p.headers || {});
  return response(status, out, cookies);
}
export function post(url, body, params) {
  return handle('POST', url, body, params);
}
export function get(url, params) {
  return handle('GET', url, null, params);
}
export function expectedStatuses(...codes) {
  return { codes };
}
export default { post, get, expectedStatuses };
