// k6 压测脚本的公共部分（规格第 1.5 节非功能目标、第 17.1 节 "性能测试：k6，每个里程碑运行，结果入库对比"）。
//
// 环境变量：
//   MANIFEST     test/perf/datagen 输出的清单（必填），含服务地址、压测用户、应用与样本记录 ID、MCP 令牌
//   BASE_URL     覆盖清单中的服务地址；ORIGIN 覆盖 Origin（server.public_url）
//   RESULT_DIR   handleSummary 写出结果 JSON 的目录（默认 results），由 test/perf/perfresult 入库对比
//   RUN_LABEL    本次运行的标签（例如提交号或里程碑），写入结果
//   XFF          为 1 时登录请求带每个 VU 不同的 X-Forwarded-For。/auth/* 按客户端 IP 限流（20 次/分钟、突发 30，
//                第 9.2.1 节），500 个并发用户从同一台压测机登录需要把压测机地址加入 server.trusted_proxies 并开启此项
//
// 能力调用按用户限流（第 8.12 节，默认读 20、写 5 次/秒/用户）：各场景让每个 VU 使用不同的压测用户，单个 VU 的速率
// 低于限额；MCP 场景只有一个服务账号，需要 datagen -ratelimit-read / -ratelimit-write 提高限额。
//
// 第 1.5 节的指标（单实例 8 vCPU / 16 GB，PG 同规格独立部署）：
//   get P95 ≤ 50 ms；query（≤ 50 行，命中索引）P95 ≤ 150 ms；create / update P95 ≤ 150 ms；
//   写入 ≥ 300 次/秒；读取 ≥ 2000 次/秒；5000 注册用户、500 并发在线；50 个应用；启动 ≤ 10 秒。
import http from 'k6/http';
import { check, fail } from 'k6';

export const manifest = JSON.parse(open(__ENV.MANIFEST || fail('需要环境变量 MANIFEST（datagen 输出的清单）')));
export const BASE = (__ENV.BASE_URL || manifest.baseUrl).replace(/\/$/, '');
export const ORIGIN = (__ENV.ORIGIN || manifest.origin || BASE).replace(/\/$/, '');
export const SESSION_COOKIE = '__Host-zeokeel_sid';

// 第 1.5 节延迟目标（毫秒）。
export const TARGET = { getP95: 50, queryP95: 150, writeP95: 150, readRPS: 2000, writeRPS: 300, onlineUsers: 500, users: 5000, apps: 50 };

export function pick(arr) {
  return arr[Math.floor(Math.random() * arr.length)];
}

export function pickApp() {
  return pick(manifest.apps);
}

// login 以压测用户登录，返回会话 Cookie 值。__Host- Cookie 要求 Secure，http 压测环境下 k6 的 cookie jar 不会回传，
// 因此手动保存。
// key 决定 XFF 地址（默认当前 VU；setup() 中 __VU 为 0，预登录按序号区分）。
export function login(username, password, key = __VU) {
  const headers = { 'Content-Type': 'application/json', Origin: ORIGIN };
  if (__ENV.XFF === '1') {
    headers['X-Forwarded-For'] = `10.${(key >> 16) & 255}.${(key >> 8) & 255}.${key & 255}`;
  }
  const res = http.post(`${BASE}/auth/login`, JSON.stringify({ username, password }), {
    headers,
    tags: { cap: 'login' },
    jar: null,
  });
  check(res, { '登录成功': (r) => r.status === 200 });
  const c = res.cookies[SESSION_COOKIE];
  if (!c || c.length === 0) {
    fail(`用户 ${username} 登录失败：HTTP ${res.status} ${res.body}`);
  }
  return c[0].value;
}

// preLogin 在 setup() 中为 n 个 VU 预先登录（计时前，登录不计入场景请求），返回会话列表；
// 第 v 个 VU 用 sids[(v - 1) % n]，与迭代中登录时的用户分配一致。
export function preLogin(n) {
  const sids = [];
  for (let i = 0; i < n; i += 1) {
    sids.push(login(userFor(i), manifest.password, i + 1));
  }
  return { sids };
}

// sessionFor 返回当前 VU 在 setup() 中预登录的会话。
export function sessionFor(data) {
  return data.sids[(__VU - 1) % data.sids.length];
}

// userFor 返回第 i 个压测用户名（在 5000 个注册用户中轮转）。
export function userFor(i) {
  return manifest.users[i % manifest.users.length];
}

// call 调用能力入口 POST /api/call/{capabilityId}（第 10.11 节）。tag cap 为动词（get、query、create、update…），
// 阈值按它分别统计。accept 是视为成功的状态码（默认 [200]；并发修改同一记录时 409 conflict 属于预期结果）。
export function call(sid, capabilityId, args, verb, accept) {
  const ok = accept || [200];
  const res = http.post(`${BASE}/api/call/${capabilityId}`, JSON.stringify(args), {
    headers: { 'Content-Type': 'application/json', Origin: ORIGIN, Cookie: `${SESSION_COOKIE}=${sid}` },
    tags: { cap: verb, name: `call:${verb}` },
    jar: null,
    responseCallback: http.expectedStatuses(...ok),
  });
  check(res, { [`${verb} 成功`]: (r) => ok.includes(r.status) });
  return res;
}

// mcp 以 Bearer 令牌向应用端点发送一条无状态 JSON-RPC 请求（MCP 2025-11-25 无状态请求，第 10.10.1 节）。
// 响应可能是 JSON 或 SSE；返回解析出的 JSON-RPC 响应对象（失败时为 null）。
let rpcSeq = 0;
export function mcp(token, appKey, method, params, tag) {
  rpcSeq += 1;
  const res = http.post(`${BASE}/mcp/apps/${appKey}`, JSON.stringify({ jsonrpc: '2.0', id: rpcSeq, method, params: params || {} }), {
    headers: {
      'Content-Type': 'application/json',
      Accept: 'application/json, text/event-stream',
      'MCP-Protocol-Version': '2025-11-25',
      Authorization: `Bearer ${token}`,
    },
    tags: { cap: tag, name: `mcp:${tag}` },
  });
  const msg = parseRPC(res.body || '');
  check(res, {
    [`${tag} 200`]: (r) => r.status === 200,
    [`${tag} 无 JSON-RPC 错误`]: () => msg !== null && !msg.error && !(msg.result && msg.result.isError),
  });
  return msg;
}

export function parseRPC(body) {
  const tryParse = (s) => {
    try {
      const v = JSON.parse(s);
      return v && v.jsonrpc === '2.0' && 'id' in v ? v : null;
    } catch (e) {
      return null;
    }
  };
  const direct = tryParse(body);
  if (direct) return direct;
  for (const line of body.split('\n')) {
    if (line.startsWith('data:')) {
      const v = tryParse(line.slice(5).trim());
      if (v) return v;
    }
  }
  return null;
}

// item 返回一条新记录的字段（与 datagen.ItemRecord 的值域一致）。
export function newItem() {
  const n = Math.floor(Math.random() * 1e9);
  const statuses = ['open', 'doing', 'done', 'closed'];
  const due = new Date(Date.UTC(2026, 0, 1) + Math.floor(Math.random() * 730) * 86400000).toISOString().slice(0, 10);
  return {
    name: `压测新建 ${n}`,
    code: `K${n}`,
    status: pick(statuses),
    amount: `${Math.floor(Math.random() * 100000)}.${String(Math.floor(Math.random() * 100)).padStart(2, '0')}`,
    qty: Math.floor(Math.random() * 1000),
    due_date: due,
  };
}

// queryArgs 是第 1.5 节 query 场景：≤ 50 行、命中索引 (status, due_date)。
export function queryArgs() {
  return {
    filter: { field: 'status', op: 'eq', value: pick(['open', 'doing', 'done', 'closed']) },
    sort: [{ field: 'due_date', dir: 'asc' }],
    fields: ['name', 'code', 'status', 'amount', 'due_date'],
    limit: 50,
  };
}

// summary 把 k6 的汇总数据写入 RESULT_DIR/<scenario>.json（test/perf/perfresult ingest 的输入），并在标准输出打印概要。
export function summary(scenario) {
  return (data) => {
    const dir = __ENV.RESULT_DIR || 'results';
    const out = {
      scenario,
      label: __ENV.RUN_LABEL || '',
      finishedAt: new Date().toISOString(),
      metrics: data.metrics,
    };
    const lines = [`场景 ${scenario}`];
    for (const [name, m] of Object.entries(data.metrics)) {
      if (!name.includes('{') && !['http_req_duration', 'http_reqs', 'iterations', 'checks', 'http_req_failed', 'dropped_iterations'].includes(name)) continue;
      const v = m.values || {};
      const parts = Object.entries(v).map(([k, x]) => `${k}=${typeof x === 'number' ? x.toFixed(2) : x}`);
      const failed = Object.values(m.thresholds || {}).some((t) => !t.ok);
      lines.push(`  ${failed ? 'FAIL' : 'ok  '} ${name}: ${parts.join(' ')}`);
    }
    return { [`${dir}/${scenario}.json`]: JSON.stringify(out, null, 2), stdout: lines.join('\n') + '\n' };
  };
}
