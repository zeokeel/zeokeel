// 不显示 DSL 编辑器的页面（MCP Apps 第 12.8 节、移动端第 12.9 节）在构建时用本桩替换 @zeokeel/dsl-editor：
// @zeokeel/assistant 的 ChangeList 懒加载 Monaco，这些页面用不到，也不必为它配置 worker 解析。
export function DslDiffEditor(): null {
  return null
}
export function DslEditor(): null {
  return null
}
