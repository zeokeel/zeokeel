// 冒烟运行一个 k6 脚本：node --import ./register.mjs run.mjs <脚本> [迭代次数]
// 用桩替代 k6 运行时与被测服务，执行 init、若干次 default 与 handleSummary，检查脚本没有运行时错误、
// 发出的请求符合接口约定（Origin、会话 Cookie、Content-Type、MCP 头）、阈值引用的子指标都有对应的 cap 标签。
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { stats } from './k6.mjs';
import { requests } from './http.mjs';

const script = resolve(process.argv[2]);
const iterations = Number(process.argv[3] || 50);
const manifestPath = new URL('manifest.json', import.meta.url).pathname;
const manifest = JSON.parse(readFileSync(manifestPath, 'utf8'));

globalThis.__ENV = { MANIFEST: manifestPath, ADMIN_PASSWORD: 'admin-pass', RESULT_DIR: '/tmp/results' };
globalThis.__VU = 1;
globalThis.open = (p) => readFileSync(p, 'utf8');

let created = 0;
let publishedStamp = null;
globalThis.__fake = (method, url, body, headers) => {
  const json = (h) => h['Content-Type'] === 'application/json';
  if (url.pathname === '/auth/login') {
    if (headers.Origin !== manifest.origin || !json(headers)) return [403, { code: 'forbidden' }];
    return [200, {}, { '__Host-zeokeel_sid': [{ value: 'sid-' + body.username }] }];
  }
  if (url.pathname.startsWith('/api/')) {
    if (headers.Origin !== manifest.origin || !/^__Host-zeokeel_sid=sid-/.test(headers.Cookie || '')) return [401, { code: 'unauthenticated' }];
    if (url.pathname === '/api/capabilities') return [200, { items: [{ title: publishedStamp ? `查询工单 ${publishedStamp}` : '查询工单' }] }];
    if (method !== 'POST' || !json(headers)) return [400, { code: 'invalid_input' }];
    const cap = url.pathname.slice('/api/call/'.length);
    const rest = cap.split('.').slice(1).join('.');
    const verb = rest.startsWith('item.') ? rest.slice('item.'.length) : rest;
    switch (verb) {
      case 'get':
        if (!body.id) return [400, { code: 'invalid_input' }];
        return [200, { id: body.id, row_version: 1 }];
      case 'query':
        if (!(body.limit <= 50) || !body.filter) return [400, { code: 'invalid_input' }];
        return [200, { items: [{ id: 'r1', row_version: 2 }] }];
      case 'create':
        if (!body.name || !body.due_date) return [400, { code: 'validation_failed' }];
        created += 1;
        return [200, { id: `n${created}`, row_version: 1 }];
      case 'update':
        if (!body.id || !body.row_version) return [400, { code: 'invalid_input' }];
        return [200, { id: body.id, row_version: body.row_version + 1 }];
      case 'dsl.get':
        return [200, { source: 'kind: Object\nmetadata:\n  name: item\n  id: obj_01M9NQSHET71R03YPEHJHKZ3WY\n  title: 工单\n' }];
      case 'dsl.draft.save': {
        const m = /title: 工单 (压测 \d+)/.exec(body.source);
        if (!m) return [200, { valid: false }];
        publishedStamp = m[1];
        return [200, { valid: true, contentHash: 'h' }];
      }
      case 'dsl.publish':
        return [428, { code: 'confirmation_required', confirmationId: 'c1' }];
    }
    if (cap === 'platform.confirmation.decide') return [200, { id: body.id, status: 'executed', result: {} }];
    return [404, { code: 'not_found', message: cap }];
  }
  if (url.pathname.startsWith('/mcp/apps/')) {
    if (!headers.Authorization || !headers['MCP-Protocol-Version'] || !/text\/event-stream/.test(headers.Accept || '')) return [400, 'bad'];
    const name = body.params && body.params.name;
    if (body.method === 'tools/call' && !/^item_(query|get)$/.test(name)) return [200, { jsonrpc: '2.0', id: body.id, error: { code: -32602 } }];
    return [200, `event: message\ndata: ${JSON.stringify({ jsonrpc: '2.0', id: body.id, result: { tools: [] } })}\n\n`];
  }
  return [404, 'not found'];
};

const mod = await import(script);
const opts = mod.options || {};
// read / write 在 setup() 中为预分配的 VU 登录（计时前，避免开头的登录风暴挤掉迭代），迭代中不再登录。
const preLogin = /\/(read|write)\.js$/.test(script);
if (preLogin && typeof mod.setup !== 'function') {
  console.error('read / write 脚本应在 setup() 中预先登录');
  process.exit(1);
}
const data = typeof mod.setup === 'function' ? await mod.setup() : undefined;
const loginsBefore = requests.filter((r) => r.tags.cap === 'login').length;
for (let i = 0; i < iterations; i += 1) {
  globalThis.__VU = 1 + (i % 7);
  await mod.default(data);
}
if (preLogin && requests.filter((r) => r.tags.cap === 'login').length !== loginsBefore) {
  console.error('read / write 迭代中不应再登录');
  process.exit(1);
}
if (stats.failed.length > 0) {
  console.error('检查失败：', [...new Set(stats.failed)].join('、'));
  process.exit(1);
}
const tags = new Set(requests.map((r) => r.tags.cap));
for (const name of Object.keys(opts.thresholds || {})) {
  const m = /\{cap:([^}]+)\}/.exec(name);
  if (m && !tags.has(m[1])) {
    console.error(`阈值 ${name} 没有对应的请求（已有标签：${[...tags].join(', ')}）`);
    process.exit(1);
  }
}
if (typeof mod.handleSummary === 'function') {
  const out = mod.handleSummary({ metrics: { http_req_duration: { values: { 'p(95)': 12.5 }, thresholds: { 'p(95)<50': { ok: true } } } } });
  const file = Object.keys(out).find((k) => k.endsWith('.json'));
  if (!file || JSON.parse(out[file]).scenario === undefined) {
    console.error('handleSummary 没有输出结果 JSON');
    process.exit(1);
  }
}
console.log(`ok ${process.argv[2]}：${requests.length} 个请求，${stats.checks} 个检查，标签 ${[...tags].join(', ')}`);
