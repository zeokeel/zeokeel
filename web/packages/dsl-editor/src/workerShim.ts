// monaco-yaml 5.5.1（经 monaco-worker-manager 2.0）仍以旧 API 调用
// monaco.editor.createWebWorker({ label, moduleId, createData })；monaco-editor 0.58 的该 API 只接受
// { worker, host, keepIdleModels }，旧参数会导致 "Cannot read properties of undefined (reading 'label')"，
// 回退到主线程后 YAML 校验报 "Missing requestHandler or method: doValidation"。
// 这里按 monaco-editor 0.58 内置语言的做法（esm/vs/internal/common/workers.js）适配旧参数。

type Monaco = typeof import('monaco-editor/editor/editor.api')

interface LegacyOptions {
  label?: string
  moduleId?: string
  createData?: unknown
  host?: unknown
  keepIdleModels?: boolean
  worker?: unknown
}

interface Env {
  getWorker?: (workerId: string, label: string) => Worker | Promise<Worker>
}

/** 返回一个 monaco 包装：editor.createWebWorker 兼容旧式参数，其余成员不变。 */
export function withLegacyCreateWebWorker(monaco: Monaco, env: () => Env | undefined): Monaco {
  const original = monaco.editor.createWebWorker
  const createWebWorker = (opts: LegacyOptions) => {
    if (opts.worker !== undefined) return original(opts as never)
    const getWorker = env()?.getWorker
    if (!getWorker) throw new Error('缺少 MonacoEnvironment.getWorker')
    const worker = Promise.resolve(getWorker('workerMain.js', opts.label ?? 'monaco-editor-worker')).then((w) => {
      // worker 端（monaco-worker-manager/worker）：第一条消息触发初始化，第二条消息为 createData
      w.postMessage('ignore')
      w.postMessage(opts.createData)
      return w
    })
    return original({ worker, host: opts.host, keepIdleModels: opts.keepIdleModels } as never)
  }
  return { ...monaco, editor: { ...monaco.editor, createWebWorker } } as Monaco
}
