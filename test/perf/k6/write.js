// 写入场景（第 1.5 节）：恒定到达率 WRITE_RPS（默认 300 次/秒）的 create 与 update（各半，update 修改本 VU 新建的记录，
// 带 row_version）。阈值：create / update P95 ≤ 150 ms、达到吞吐、失败率 < 0.1%。
// 写入按用户限流 5 次/秒（第 8.12 节）：默认 150 个 VU 各约 2 次/秒。
//   k6 run -e MANIFEST=manifest.json test/perf/k6/write.js
import { TARGET, preLogin, sessionFor, pickApp, call, newItem, summary } from './lib.js';

const rate = Number(__ENV.WRITE_RPS || TARGET.writeRPS);

// 预分配的 VU 数：setup() 为它们预先登录（本机基线第 4.1 节：开头的登录风暴会挤掉迭代）
const vus = Number(__ENV.VUS || 150);

export const options = {
  setupTimeout: __ENV.SETUP_TIMEOUT || '10m',
  scenarios: {
    write: {
      executor: 'constant-arrival-rate',
      rate,
      timeUnit: '1s',
      duration: __ENV.DURATION || '5m',
      preAllocatedVUs: vus,
      maxVUs: Number(__ENV.MAX_VUS || 150),
    },
  },
  thresholds: {
    'http_req_duration{cap:create}': [`p(95)<${TARGET.writeP95}`],
    'http_req_duration{cap:update}': [`p(95)<${TARGET.writeP95}`],
    'http_req_failed{cap:create}': ['rate<0.001'],
    'http_req_failed{cap:update}': ['rate<0.001'],
    dropped_iterations: ['count<=' + Math.ceil(rate)],
    checks: ['rate>0.999'],
  },
};

const mine = []; // 本 VU 新建的记录：{cap, id, row_version}

export function setup() {
  return preLogin(vus);
}

export default function (data) {
  const sid = sessionFor(data);
  if (mine.length > 0 && Math.random() < 0.5) {
    const r = mine[Math.floor(Math.random() * mine.length)];
    const res = call(sid, `${r.prefix}.update`, { id: r.id, row_version: r.row_version, status: 'doing', qty: Math.floor(Math.random() * 1000) }, 'update');
    if (res.status === 200) {
      r.row_version = res.json('row_version') || r.row_version + 1;
    }
    return;
  }
  const app = pickApp();
  const prefix = `${app.key}.${app.object}`;
  const res = call(sid, `${prefix}.create`, newItem(), 'create');
  if (res.status === 200 && mine.length < 200) {
    mine.push({ prefix, id: res.json('id'), row_version: res.json('row_version') || 1 });
  }
}

export const handleSummary = summary('write');
