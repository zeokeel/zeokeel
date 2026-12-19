// 读取场景（第 1.5 节）：恒定到达率 READ_RPS（默认 2000 次/秒）的 get 与 query 混合（默认 80% get），
// 分布在全部应用上。阈值：get P95 ≤ 50 ms、query P95 ≤ 150 ms、没有因 VU 不足而丢弃的迭代（达到吞吐）、失败率 < 0.1%。
//   k6 run -e MANIFEST=manifest.json test/perf/k6/read.js
import { TARGET, preLogin, sessionFor, pickApp, pick, call, queryArgs, summary } from './lib.js';

const rate = Number(__ENV.READ_RPS || TARGET.readRPS);
const getShare = Number(__ENV.GET_SHARE || 0.8);

// 预分配的 VU 数：setup() 为它们预先登录（本机基线第 4.1 节：开头的登录风暴会挤掉迭代）
const vus = Number(__ENV.VUS || 300);

export const options = {
  setupTimeout: __ENV.SETUP_TIMEOUT || '10m',
  scenarios: {
    read: {
      executor: 'constant-arrival-rate',
      rate,
      timeUnit: '1s',
      duration: __ENV.DURATION || '5m',
      preAllocatedVUs: vus,
      maxVUs: Number(__ENV.MAX_VUS || 600),
    },
  },
  thresholds: {
    'http_req_duration{cap:get}': [`p(95)<${TARGET.getP95}`],
    'http_req_duration{cap:query}': [`p(95)<${TARGET.queryP95}`],
    'http_req_failed{cap:get}': ['rate<0.001'],
    'http_req_failed{cap:query}': ['rate<0.001'],
    dropped_iterations: ['count<=' + Math.ceil(rate)], // 允许启动阶段 1 秒的丢弃
    checks: ['rate>0.999'],
  },
};


export function setup() {
  return preLogin(vus);
}

export default function (data) {
  const sid = sessionFor(data);
  const app = pickApp();
  if (Math.random() < getShare) {
    call(sid, `${app.key}.${app.object}.get`, { id: pick(app.sampleIds) }, 'get');
  } else {
    call(sid, `${app.key}.${app.object}.query`, queryArgs(), 'query');
  }
}

export const handleSummary = summary('read');
