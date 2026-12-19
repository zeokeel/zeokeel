/// <reference path="./workers.d.ts" />
import { useEffect, useRef } from 'react'

export interface DslDiffEditorProps {
  /** 修改前的 YAML（新增项为空字符串）。 */
  before: string
  /** 修改后的 YAML（删除项为空字符串）。 */
  after: string
  height?: number | string
  /** 并排（默认）或行内显示。 */
  sideBySide?: boolean
  /** 明暗（随界面的明暗方案，默认浅色）。 */
  theme?: 'light' | 'dark'
}

/** 界面明暗对应的 Monaco 主题（Monaco 主题为全局设置，创建编辑器时一并指定）。 */
export function monacoTheme(scheme: 'light' | 'dark' | undefined): 'vs' | 'vs-dark' {
  return scheme === 'dark' ? 'vs-dark' : 'vs'
}

type Monaco = typeof import('monaco-editor/editor/editor.api')

let loading: Promise<Monaco> | undefined

/** 按需加载 Monaco 与 YAML 语法高亮（只读差异不需要 monaco-yaml 的语言服务）。 */
function loadMonaco(): Promise<Monaco> {
  loading ??= (async () => {
    const [monaco, EditorWorker] = await Promise.all([
      import('monaco-editor/editor/editor.api'),
      import('monaco-editor/editor/editor.worker?worker'),
      import('monaco-editor/languages/definitions/yaml/register'),
    ])
    globalThis.MonacoEnvironment ??= { getWorker: () => new EditorWorker.default() }
    return monaco
  })()
  return loading
}

/** 只读 YAML 差异（Monaco DiffEditor），用于变更清单的 "查看差异"（第 12.10.4 节 ChangeList）。 */
export function DslDiffEditor({ before, after, height = 420, sideBySide = true, theme }: DslDiffEditorProps) {
  const host = useRef<HTMLDivElement>(null)
  useEffect(() => {
    let disposed = false
    let cleanup = () => {}
    void loadMonaco().then((monaco) => {
      if (disposed || !host.current) return
      const original = monaco.editor.createModel(before, 'yaml')
      const modified = monaco.editor.createModel(after, 'yaml')
      const editor = monaco.editor.createDiffEditor(host.current, {
        readOnly: true,
        originalEditable: false,
        automaticLayout: true,
        renderSideBySide: sideBySide,
        minimap: { enabled: false },
        scrollBeyondLastLine: false,
        renderOverviewRuler: false,
        fontSize: 13,
        theme: monacoTheme(theme),
      })
      editor.setModel({ original, modified })
      cleanup = () => {
        editor.dispose()
        original.dispose()
        modified.dispose()
      }
    })
    return () => {
      disposed = true
      cleanup()
    }
  }, [before, after, sideBySide, theme])
  return <div ref={host} style={{ height }} data-testid="dsl-diff-editor" data-theme={theme ?? 'light'} />
}
