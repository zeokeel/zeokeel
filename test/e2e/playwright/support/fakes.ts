// v2 端到端（第 17.3 节 9–15）的外部假服务：OpenAI 兼容模型假服务 fakellm 与记录请求的外部 HTTP 假服务 extsink。
// 两者是 Go 可执行程序（test/e2e/fakellm/cmd/fakellm、test/e2e/extsink/cmd/extsink，只用标准库），这里只负责
// 构建、启动、读取其公布的地址（标准输出 "<NAME>=<URL>" 一行）与调用控制接口。只用 Node 内置模块。
//
// 用法（globalSetup 或 beforeAll 中）：
//   const llm = await startFakeLLM({ apiKey: 'sk-e2e', script })   // 模型 base_url = `${llm.url}/v1`
//   const sink = await startExtSink()
//   ...
//   expect(await sink.requests()).toHaveLength(0)
//   await llm.stop(); await sink.stop()
//
// 环境变量：ZEOKEEL_E2E_FAKELLM_BIN / ZEOKEEL_E2E_EXTSINK_BIN 指向已构建的二进制；未设置时用 go build 构建到临时目录。
// zeokeel 侧需在配置中开启 assistant.enabled（第 14.2 节）；出站请求默认允许回环 / 内网地址，不需要白名单（第 16.6 节、ADR-027）。
import { type ChildProcess, execFileSync, spawn } from 'node:child_process'
import { existsSync, mkdtempSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { createInterface } from 'node:readline'
import { fileURLToPath } from 'node:url'

const repoRoot = resolve(fileURLToPath(new URL('../../../../', import.meta.url)))

/** fakellm 脚本（与 Go 包 fakellm.Script 的 JSON 结构相同）。 */
export interface FakeLLMScript {
  cases: Array<{
    name: string
    model?: string
    match?: string
    turns: Array<{
      text?: string
      toolCalls?: Array<{ id?: string; name: string; arguments?: Record<string, unknown> | string }>
      finishReason?: string
      expectLast?: string
      status?: number
      error?: string
      delayMs?: number
    }>
  }>
}

/** fakellm 记录的一次模型请求。 */
export interface FakeLLMRequest {
  at: string
  model: string
  stream: boolean
  messages: Array<{ role: string; content: string; toolCallId?: string }>
  tools?: string[]
  case?: string
  turn: number
  error?: string
}

/** extsink 记录的一次请求。 */
export interface SinkRequest {
  at: string
  method: string
  host: string
  path: string
  query?: string
  header: Record<string, string[]>
  body?: string
}

interface Running {
  url: string
  stop(): Promise<void>
}

function binary(envName: string, pkg: string, name: string): string {
  const given = process.env[envName]
  if (given && existsSync(given)) return given
  const out = join(mkdtempSync(join(tmpdir(), `zeokeel-${name}-`)), name)
  execFileSync('go', ['build', '-o', out, pkg], {
    cwd: repoRoot,
    env: { ...process.env, GOTOOLCHAIN: 'local', CGO_ENABLED: '0' },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  return out
}

async function launch(bin: string, args: string[], announce: string): Promise<Running> {
  const child: ChildProcess = spawn(bin, args, { stdio: ['ignore', 'pipe', 'inherit'] })
  const url = await new Promise<string>((ok, fail) => {
    const timer = setTimeout(() => fail(new Error(`${bin} 启动超时`)), 30_000)
    child.once('exit', (code) => fail(new Error(`${bin} 提前退出：${code}`)))
    if (!child.stdout) return fail(new Error('没有标准输出'))
    const rl = createInterface({ input: child.stdout })
    rl.on('line', (line) => {
      const prefix = `${announce}=`
      if (line.startsWith(prefix)) {
        clearTimeout(timer)
        ok(line.slice(prefix.length).trim())
      }
    })
  })
  return {
    url,
    async stop() {
      if (child.exitCode !== null) return
      const exited = new Promise((ok) => child.once('exit', ok))
      child.kill('SIGINT')
      await Promise.race([exited, new Promise((ok) => setTimeout(ok, 5_000))])
      if (child.exitCode === null) child.kill('SIGKILL')
    },
  }
}

async function json<T>(r: Response): Promise<T> {
  if (!r.ok) throw new Error(`${r.url}：${r.status} ${await r.text()}`)
  return (await r.json()) as T
}

export interface FakeLLM extends Running {
  setScript(script: FakeLLMScript): Promise<void>
  requests(): Promise<FakeLLMRequest[]>
  /** 未命中、脚本已用完或 expectLast 不满足的请求原因。 */
  errors(): Promise<string[]>
  reset(): Promise<void>
}

export async function startFakeLLM(opts: { apiKey?: string; script?: FakeLLMScript } = {}): Promise<FakeLLM> {
  const bin = binary('ZEOKEEL_E2E_FAKELLM_BIN', './test/e2e/fakellm/cmd/fakellm', 'fakellm')
  const args = ['-listen', '127.0.0.1:0']
  if (opts.apiKey) args.push('-api-key', opts.apiKey)
  const s = await launch(bin, args, 'FAKELLM_URL')
  const llm: FakeLLM = {
    ...s,
    async setScript(script) {
      const r = await fetch(`${s.url}/_fakellm/script`, { method: 'POST', body: JSON.stringify(script) })
      if (r.status !== 204) throw new Error(`设置脚本失败：${r.status} ${await r.text()}`)
    },
    requests: async () => (await json<FakeLLMRequest[] | null>(await fetch(`${s.url}/_fakellm/requests`))) ?? [],
    errors: async () => (await llm.requests()).flatMap((r) => (r.error ? [r.error] : [])),
    async reset() {
      await fetch(`${s.url}/_fakellm/reset`, { method: 'POST' })
    },
  }
  if (opts.script) await llm.setScript(opts.script)
  return llm
}

export interface ExtSink extends Running {
  requests(): Promise<SinkRequest[]>
  reset(): Promise<void>
}

export async function startExtSink(): Promise<ExtSink> {
  const bin = binary('ZEOKEEL_E2E_EXTSINK_BIN', './test/e2e/extsink/cmd/extsink', 'extsink')
  const s = await launch(bin, ['-listen', '127.0.0.1:0'], 'EXTSINK_URL')
  return {
    ...s,
    requests: async () => json<SinkRequest[]>(await fetch(`${s.url}/_sink/requests`)),
    async reset() {
      await fetch(`${s.url}/_sink/reset`, { method: 'POST' })
    },
  }
}
