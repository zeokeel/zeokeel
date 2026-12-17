// 并发在线场景（第 1.5 节 "5000 名注册用户，500 并发在线"；第 18 章 M4 验收 "5000 用户、50 个应用的压测达标"）：
// ONLINE（默认 500）个 VU 同时在线，每个 VU 模拟一个用户会话：登录 → 循环浏览（能力列表、列表查询、打开记录、偶尔新建与修改），
// 每步之间思考 1–5 秒；每 SESSION_ITERS 次迭代换一个用户重新登录，全程轮转覆盖 5000 个注册用户。
// 阈值：get / query / create / update 的 P95 目标与失败率。登录需要 XFF=1（见 lib.js）。
//   k6 run -e MANIFEST=manifest.json -e XFF=1 test/perf/k6/concurrent.js
import { sleep } from 'k6';
import http from 'k6/http';
import { TARGET, BASE, ORIGIN, SESSION_COOKIE, manifest, pickApp, pick, login, userFor, call, newItem, queryArgs, summary } from './lib.js';

const online = Number(__ENV.ONLINE || TARGET.onlineUsers);
const sessionIters = Number(__ENV.SESSION_ITERS || 20);

export const options = {
  scenarios: {
    online: {
      executor: 'ramping-vus',
      startVUs: 0,
      stages: [
        { duration: __ENV.RAMP || '2m', target: online },
        { duration: __ENV.DURATION || '10m', target: online },
        { duration: '30s', target: 0 },
      ],
      gracefulRampDown: '30s',
    },
  },
  thresholds: {
    'http_req_duration{cap:get}': [`p(95)<${TARGET.getP95}`],
    'http_req_duration{cap:query}': [`p(95)<${TARGET.queryP95}`],
    'http_req_duration{cap:create}': [`p(95)<${TARGET.writeP95}`],
    'http_req_duration{cap:update}': [`p(95)<${TARGET.writeP95}`],
    http_req_failed: ['rate<0.001'],
    checks: ['rate>0.999'],
  },
};

let sid = null;
let iters = 0;
let userIndex = 0;

function think() {
  sleep(1 + Math.random() * 4);
}

export default function () {
  if (sid === null || iters % sessionIters === 0) {
    // 轮转：第 v 个 VU 依次使用用户 v、v+ONLINE、v+2·ONLINE…（模 5000）
    userIndex = (__VU - 1) + online * Math.floor(iters / sessionIters);
    sid = login(userFor(userIndex), manifest.password);
  }
  iters += 1;
  const app = pickApp();
  const prefix = `${app.key}.${app.object}`;
  if (iters % sessionIters === 1) {
    http.get(`${BASE}/api/capabilities?app=${app.key}`, {
      headers: { Origin: ORIGIN, Cookie: `${SESSION_COOKIE}=${sid}` },
      tags: { cap: 'capabilities', name: 'capabilities' },
      jar: null,
    });
  }
  const list = call(sid, `${prefix}.query`, queryArgs(), 'query');
  think();
  const items = list.status === 200 ? list.json('items') || [] : [];
  const target = items.length > 0 ? pick(items) : { id: pick(app.sampleIds) };
  call(sid, `${prefix}.get`, { id: target.id }, 'get');
  think();
  const r = Math.random();
  if (r < 0.1) {
    call(sid, `${prefix}.create`, newItem(), 'create');
    think();
  } else if (r < 0.2 && target.row_version) {
    call(sid, `${prefix}.update`, { id: target.id, row_version: target.row_version, qty: Math.floor(Math.random() * 1000) }, 'update', [200, 409]);
    think();
  }
}

export const handleSummary = summary('concurrent');
