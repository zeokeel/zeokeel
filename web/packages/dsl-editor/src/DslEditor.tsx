/// <reference path="./workers.d.ts" />
import { useEffect, useRef } from 'react'
import { monacoTheme } from './DslDiffEditor.tsx'
import { combinedDslSchema, type DslError, type KindSchema, toMarkers } from './schema.ts'
import { withLegacyCreateWebWorker } from './workerShim.ts'

export interface DslEditorProps {
  /** 资源的原始 YAML 文本（保留注释和键顺序，第 12.5 节）。 */
  value: string
  onChange: (value: string) => void
  /** <app>.dsl.schema 返回的各 kind 的 JSON Schema。 */
  kindSchemas: Readonly<Record<string, KindSchema>>
  /** draft.validate 的错误，标注到行号。 */
  errors?: readonly DslError[]
  /** 模型 URI 的路径部分，例如 crm/objects/opportunity.yaml。 */
  path: string
  height?: number | string
  /** 要定位的行（1 起）：编辑器加载后滚动到该行并把光标放在行首。 */
  revealLine?: number
  /** 明暗（随界面的明暗方案，默认浅色）。 */
  theme?: 'light' | 'dark'
}

type Monaco = typeof import('monaco-editor/editor/editor.api')

type Loaded = { monaco: Monaco; yaml: import('monaco-yaml').MonacoYaml }

let monacoPromise: Promise<Loaded> | undefined

/** 按需加载 Monaco（体积大，不进首屏）。worker 由 Vite 打包为同源文件（CSP worker-src 'self' blob:）。 */
function loadMonaco(): Promise<Loaded> {
  monacoPromise ??= (async () => {
    const [monaco, { configureMonacoYaml }, EditorWorker, YamlWorker] = await Promise.all([
      import('monaco-editor/editor/editor.api'),
      import('monaco-yaml'),
      import('monaco-editor/editor/editor.worker?worker'),
      import('./yaml.worker.ts?worker'),
    ])
    globalThis.MonacoEnvironment = {
      getWorker(_id: string, label: string) {
        return label === 'yaml' ? new YamlWorker.default() : new EditorWorker.default()
      },
    }
    const yaml = configureMonacoYaml(
      withLegacyCreateWebWorker(monaco, () => globalThis.MonacoEnvironment),
      {
        enableSchemaRequest: false,
        validate: true,
        completion: true,
        hover: true,
        schemas: [],
      },
    )
    return { monaco, yaml }
  })()
  return monacoPromise
}

const SCHEMA_URI = 'zeokeel://dsl/schema.json'

function reveal(editor: import('monaco-editor/editor/editor.api').editor.IStandaloneCodeEditor, line: number) {
  editor.revealLineInCenter(line)
  editor.setPosition({ lineNumber: line, column: 1 })
  editor.focus()
}

export function DslEditor({
  value,
  onChange,
  kindSchemas,
  errors,
  path,
  height = 480,
  revealLine,
  theme,
}: DslEditorProps) {
  const host = useRef<HTMLDivElement>(null)
  const editorRef = useRef<import('monaco-editor/editor/editor.api').editor.IStandaloneCodeEditor | null>(null)
  const monacoRef = useRef<Monaco | null>(null)
  const onChangeRef = useRef(onChange)
  onChangeRef.current = onChange
  const revealRef = useRef(revealLine)
  revealRef.current = revealLine

  // 创建编辑器（每个 path 一个模型）。value 的外部变化由下一个 effect 同步，不重建编辑器。
  // biome-ignore lint/correctness/useExhaustiveDependencies: 只在 path / schema 变化时重建
  useEffect(() => {
    let disposed = false
    void loadMonaco().then(async ({ monaco, yaml }) => {
      if (disposed || !host.current) return
      monacoRef.current = monaco
      await yaml.update({
        enableSchemaRequest: false,
        schemas: [{ uri: SCHEMA_URI, fileMatch: ['**/*.yaml'], schema: combinedDslSchema(kindSchemas) }],
      })
      const uri = monaco.Uri.parse(`file:///${path}`)
      const model = monaco.editor.getModel(uri) ?? monaco.editor.createModel(value, 'yaml', uri)
      const editor = monaco.editor.create(host.current, {
        model,
        automaticLayout: true,
        minimap: { enabled: false },
        theme: monacoTheme(theme),
      })
      editor.onDidChangeModelContent(() => onChangeRef.current(model.getValue()))
      editorRef.current = editor
      if (revealRef.current) reveal(editor, revealRef.current)
    })
    return () => {
      disposed = true
      editorRef.current?.getModel()?.dispose()
      editorRef.current?.dispose()
      editorRef.current = null
    }
  }, [path, kindSchemas])

  useEffect(() => {
    const model = editorRef.current?.getModel()
    if (model && model.getValue() !== value) model.setValue(value)
  }, [value])

  useEffect(() => {
    if (editorRef.current && revealLine) reveal(editorRef.current, revealLine)
  }, [revealLine])

  // 明暗切换时不重建编辑器，直接切换主题
  useEffect(() => {
    monacoRef.current?.editor.setTheme(monacoTheme(theme))
  }, [theme])

  useEffect(() => {
    const monaco = monacoRef.current
    const model = editorRef.current?.getModel()
    if (monaco && model) monaco.editor.setModelMarkers(model, 'zeokeel-dsl', toMarkers(errors ?? []))
  }, [errors])

  return (
    <div
      ref={host}
      style={{ height, border: '1px solid var(--zk-color-border, rgba(5, 5, 5, 0.06))' }}
      data-testid="dsl-editor"
      data-reveal-line={revealLine}
      data-theme={theme ?? 'light'}
    />
  )
}
