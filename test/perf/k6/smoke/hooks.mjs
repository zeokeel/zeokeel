// node 模块解析钩子：把 k6 内置模块解析到本目录的桩实现（只用于语法与逻辑冒烟检查，不发真实请求）。
const stubs = { k6: 'k6.mjs', 'k6/http': 'http.mjs', 'k6/metrics': 'metrics.mjs' };
export async function resolve(specifier, context, next) {
  if (specifier in stubs) {
    return { url: new URL(stubs[specifier], import.meta.url).href, shortCircuit: true };
  }
  return next(specifier, context);
}
