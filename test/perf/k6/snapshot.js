// 注册表快照场景（第 1.5 节 "单部署 50 个应用"、"启动时间 ≤ 10 秒（50 个应用）"；第 3.8 节快照加载）：
//   1. cold：依次对每个应用的 MCP 端点做第一次 tools/list（实例刚启动或快照刚切换后，按请求构建 MCP 服务器与工具列表），
//      指标 snapshot_first_list_ms；
//   2. publish：对 PUBLISH_APPS（默认 5）个应用各发布一次只改对象标题的 DSL（非存储变更，只发布新快照），
//      指标 snapshot_publish_visible_ms = 从调用 dsl.publish 到 /api/capabilities 中出现新标题的时间
//      （写快照、NOTIFY snapshot_changed、各实例重新编译加载快照的端到端延迟）。
// 需要平台管理员（应用 admin）：ADMIN_USER（默认 admin）、ADMIN_PASSWORD。冷启动部分应在 zeokeel 重启后立即运行。
//   k6 run -e MANIFEST=manifest.json -e ADMIN_PASSWORD=… test/perf/k6/snapshot.js
import http from 'k6/http';
import { check, fail, sleep } from 'k6';
import { Trend } from 'k6/metrics';
import { BASE, ORIGIN, SESSION_COOKIE, manifest, login, call, mcp, summary } from './lib.js';

const firstList = new Trend('snapshot_first_list_ms', true);
const publishVisible = new Trend('snapshot_publish_visible_ms', true);
const publishApps = Number(__ENV.PUBLISH_APPS || 5);

export const options = {
  scenarios: { snapshot: { executor: 'shared-iterations', vus: 1, iterations: 1, maxDuration: __ENV.MAX_DURATION || '30m' } },
  thresholds: {
    snapshot_first_list_ms: ['p(95)<1000'],
    snapshot_publish_visible_ms: ['p(95)<10000'],
    checks: ['rate>0.99'],
  },
};

export default function () {
  for (const app of manifest.apps) {
    if (!app.mcpToken) continue;
    const t0 = Date.now();
    mcp(app.mcpToken, app.key, 'tools/list', {}, 'tools_list_cold');
    firstList.add(Date.now() - t0);
  }
  if (!__ENV.ADMIN_PASSWORD) {
    console.warn('未提供 ADMIN_PASSWORD：跳过发布延迟');
    return;
  }
  const sid = login(__ENV.ADMIN_USER || 'admin', __ENV.ADMIN_PASSWORD);
  for (const app of manifest.apps.slice(0, publishApps)) {
    const stamp = `压测 ${Date.now()}`;
    const cur = call(sid, `${app.key}.dsl.get`, {}, 'dsl_get');
    if (cur.status !== 200) continue;
    const source = cur.json('source').replace(/(name: item\n(?:\s+id: [^\n]*\n)?\s+title: )[^\n]*/, `$1工单 ${stamp}`);
    const saved = call(sid, `${app.key}.dsl.draft.save`, { source }, 'dsl_save');
    if (saved.status !== 200 || !saved.json('valid')) {
      fail(`保存草稿失败：${saved.body}`);
    }
    const t0 = Date.now();
    let pub = call(sid, `${app.key}.dsl.publish`, { contentHash: saved.json('contentHash') }, 'dsl_publish', [200, 428]);
    if (pub.status === 428) {
      pub = call(sid, 'platform.confirmation.decide', { id: pub.json('confirmationId'), decision: 'approve' }, 'confirm');
    }
    let visible = false;
    while (Date.now() - t0 < 60000) {
      const caps = http.get(`${BASE}/api/capabilities?app=${app.key}`, {
        headers: { Origin: ORIGIN, Cookie: `${SESSION_COOKIE}=${sid}` },
        tags: { cap: 'capabilities', name: 'capabilities' },
        jar: null,
      });
      if (caps.status === 200 && caps.body.includes(stamp)) {
        visible = true;
        break;
      }
      sleep(0.05);
    }
    check(null, { '新快照可见': () => visible });
    if (visible) {
      publishVisible.add(Date.now() - t0);
    }
  }
}

export const handleSummary = summary('snapshot');
