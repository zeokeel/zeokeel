// k6 模块桩：check 统计结果，fail 抛出异常，sleep 不等待。
export const stats = { checks: 0, failed: [] };
export function check(v, sets) {
  let ok = true;
  for (const [name, fn] of Object.entries(sets)) {
    stats.checks += 1;
    if (!fn(v)) {
      ok = false;
      stats.failed.push(name);
    }
  }
  return ok;
}
export function fail(msg) {
  throw new Error(msg);
}
export function sleep() {}
export default { check, fail, sleep };
