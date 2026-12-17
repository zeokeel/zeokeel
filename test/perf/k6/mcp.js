// MCP 场景（第 10 章；第 1.5 节没有单列 MCP 的指标，tools/call 按对应能力的目标：get ≤ 50 ms、query ≤ 150 ms；
// tools/list 以 150 ms 作参考阈值）：无状态 Streamable HTTP 请求（MCP-Protocol-Version 2025-11-25），
// 恒定到达率 MCP_RPS（默认 300 次/秒），30% tools/list、35% tools/call item_query、35% tools/call item_get。
// 需要 datagen -mcp 签发的令牌；令牌有效期有限，过期后重新运行 datagen -mcp。
//   k6 run -e MANIFEST=manifest.json test/perf/k6/mcp.js
import { fail } from 'k6';
import { TARGET, manifest, pick, mcp, queryArgs, summary } from './lib.js';

const rate = Number(__ENV.MCP_RPS || 300);
const apps = manifest.apps.filter((a) => a.mcpToken);
if (apps.length === 0) {
  fail('清单中没有 MCP 令牌：用 datagen -mcp 生成');
}

export const options = {
  scenarios: {
    mcp: {
      executor: 'constant-arrival-rate',
      rate,
      timeUnit: '1s',
      duration: __ENV.DURATION || '3m',
      preAllocatedVUs: Number(__ENV.VUS || 100),
      maxVUs: Number(__ENV.MAX_VUS || 300),
    },
  },
  thresholds: {
    'http_req_duration{cap:tools_list}': [`p(95)<${TARGET.queryP95}`],
    'http_req_duration{cap:tools_call_query}': [`p(95)<${TARGET.queryP95}`],
    'http_req_duration{cap:tools_call_get}': [`p(95)<${TARGET.getP95}`],
    'http_req_failed{cap:tools_list}': ['rate<0.001'],
    'http_req_failed{cap:tools_call_query}': ['rate<0.001'],
    'http_req_failed{cap:tools_call_get}': ['rate<0.001'],
    checks: ['rate>0.999'],
  },
};

export default function () {
  const app = pick(apps);
  const r = Math.random();
  if (r < 0.3) {
    mcp(app.mcpToken, app.key, 'tools/list', {}, 'tools_list');
  } else if (r < 0.65) {
    mcp(app.mcpToken, app.key, 'tools/call', { name: `${app.object}_query`, arguments: queryArgs() }, 'tools_call_query');
  } else {
    mcp(app.mcpToken, app.key, 'tools/call', { name: `${app.object}_get`, arguments: { id: pick(app.sampleIds) } }, 'tools_call_get');
  }
}

export const handleSummary = summary('mcp');
