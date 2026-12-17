// 构建工具（Vite）处理的导入：样式与 dsl-editor 中的 Web Worker。
declare module '*.css'
declare module '*?worker' {
  const WorkerCtor: new () => Worker
  export default WorkerCtor
}
