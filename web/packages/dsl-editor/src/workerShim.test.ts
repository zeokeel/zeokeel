import { describe, expect, it, vi } from 'vitest'
import { withLegacyCreateWebWorker } from './workerShim.ts'

function fakeMonaco() {
  const created: unknown[] = []
  const monaco = {
    languages: { marker: 1 },
    editor: {
      other: 2,
      createWebWorker: vi.fn((opts: unknown) => {
        created.push(opts)
        return { opts }
      }),
    },
  }
  return { monaco, created }
}

describe('withLegacyCreateWebWorker（monaco-yaml 5.5 使用旧的 createWebWorker({label, moduleId, createData})）', () => {
  it('旧式参数：经 MonacoEnvironment.getWorker 取 worker，先发 ignore 再发 createData，再交给新 API', async () => {
    const { monaco, created } = fakeMonaco()
    const posted: unknown[] = []
    const worker = { postMessage: (m: unknown) => posted.push(m) }
    const getWorker = vi.fn(() => worker)
    const m = withLegacyCreateWebWorker(monaco as never, () => ({ getWorker }) as never)
    m.editor.createWebWorker({ label: 'yaml', moduleId: 'monaco-yaml/yaml.worker', createData: { a: 1 } } as never)
    expect(getWorker).toHaveBeenCalledWith('workerMain.js', 'yaml')
    const opts = created[0] as { worker: Promise<unknown> }
    expect(await opts.worker).toBe(worker)
    expect(posted).toEqual(['ignore', { a: 1 }])
  })

  it('新式参数（带 worker）原样转发；其他成员保留', () => {
    const { monaco, created } = fakeMonaco()
    const m = withLegacyCreateWebWorker(monaco as never, () => undefined)
    const w = {}
    m.editor.createWebWorker({ worker: w } as never)
    expect(created[0]).toEqual({ worker: w })
    expect((m as unknown as typeof monaco).languages).toBe(monaco.languages)
    expect((m.editor as unknown as typeof monaco.editor).other).toBe(2)
  })
})
