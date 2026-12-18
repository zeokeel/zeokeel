// globalSetup：ZEOKEEL_E2E_BIN 指向的二进制存在时，用 docker 的 postgres:19.0 按第 15.3.2 节完成首次安装
// （超级用户准备 zeokeel_admin 与库 → 写配置与 KEK → zeokeel init → zeokeel doctor → zeokeel serve），
// 并把地址写入 ZEOKEEL_E2E_BASE_URL 供 real 项目使用（worker 继承 globalSetup 设置的环境变量）。
// 已设置 ZEOKEEL_E2E_BASE_URL（外部部署）或没有二进制时什么都不做，real 用例随后跳过。
// 同时启动 v2 外部假服务 fakellm / extsink（support/fakes.ts），地址写入 ZEOKEEL_E2E_FAKELLM_URL / ZEOKEEL_E2E_EXTSINK_URL。
import { type ChildProcess, execFileSync, spawn } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { existsSync, mkdtempSync, openSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { type ExtSink, type FakeLLM, startExtSink, startFakeLLM } from './fakes.ts'

export const PG_IMAGE = 'postgres:19.0'
// ADR-456：init 写入品牌固定的组名（brands/<brand>/brand.json 的 apiGroup；brand-apply 会同步此处）
export const API_GROUP = 'zeokeel.com'
export const ADMIN_USER = 'admin'
/** fakellm 要求的 API Key（AI 向导用例经 platform.settings.update 写入 assistant.api_key）。 */
export const FAKELLM_API_KEY = 'sk-e2e-fakellm'

const repoRoot = resolve(fileURLToPath(new URL('../../../../', import.meta.url)))

function log(msg: string): void {
  console.log(`[e2e setup] ${msg}`)
}

/** zeokeel 把全部 ZEOKEEL_ 前缀的环境变量当作配置项（未知项报错）：子进程不继承本测试的 ZEOKEEL_E2E_* 变量。 */
function childEnv(): NodeJS.ProcessEnv {
  return Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith('ZEOKEEL_')))
}

function sh(cmd: string, args: string[], opts: { cwd?: string; input?: string } = {}): string {
  return execFileSync(cmd, args, {
    cwd: opts.cwd,
    env: childEnv(),
    input: opts.input,
    encoding: 'utf8',
    stdio: ['pipe', 'pipe', 'pipe'],
  })
}

async function sleep(ms: number): Promise<void> {
  await new Promise((ok) => setTimeout(ok, ms))
}

async function eventually(what: string, timeoutMs: number, fn: () => Promise<boolean> | boolean): Promise<void> {
  const deadline = Date.now() + timeoutMs
  let last: unknown
  while (Date.now() < deadline) {
    try {
      if (await fn()) return
    } catch (e) {
      last = e
    }
    await sleep(300)
  }
  throw new Error(`超时：${what}${last ? `（${String(last)}）` : ''}`)
}

async function freePort(): Promise<number> {
  return new Promise((ok, fail) => {
    const s = createServer()
    s.once('error', fail)
    s.listen(0, '127.0.0.1', () => {
      const addr = s.address()
      const port = typeof addr === 'object' && addr ? addr.port : 0
      s.close(() => ok(port))
    })
  })
}

/** 在容器内以超级用户执行 SQL（每条语句单独执行：CREATE DATABASE 不能在事务块中）。 */
export function psql(container: string, db: string, ...statements: string[]): string {
  const args = ['exec', '-i', container, 'psql', '-U', 'postgres', '-d', db, '-v', 'ON_ERROR_STOP=1', '-At']
  for (const s of statements) args.push('-c', s)
  return sh('docker', args)
}

export default async function globalSetup(): Promise<(() => Promise<void>) | undefined> {
  if (process.env.ZEOKEEL_E2E_BASE_URL) {
    log(`使用已有部署 ${process.env.ZEOKEEL_E2E_BASE_URL}`)
    return undefined
  }
  const bin = process.env.ZEOKEEL_E2E_BIN
  if (!bin || !existsSync(bin)) {
    log(bin ? `二进制不存在：${bin}，跳过真实后端用例` : '未设置 ZEOKEEL_E2E_BIN，跳过真实后端用例')
    return undefined
  }

  const dir = mkdtempSync(join(tmpdir(), 'zeokeel-e2e-'))
  const container = `zeokeel-e2e-${process.pid}-${randomBytes(3).toString('hex')}`
  let serve: ChildProcess | undefined
  let llm: FakeLLM | undefined
  let sink: ExtSink | undefined

  const teardown = async () => {
    if (serve && serve.exitCode === null) {
      serve.kill('SIGINT')
      const exited = new Promise((ok) => serve?.once('exit', ok))
      await Promise.race([exited, sleep(10_000)])
      if (serve.exitCode === null) serve.kill('SIGKILL')
    }
    await Promise.all([llm?.stop(), sink?.stop()])
    try {
      sh('docker', ['rm', '-f', container])
    } catch {}
    if (!process.env.ZEOKEEL_E2E_KEEP) rmSync(dir, { recursive: true, force: true })
    else log(`保留部署目录 ${dir}`)
  }

  // 运行被中断（Ctrl-C、CI 超时）时也清理容器与 serve 进程
  for (const sig of ['SIGINT', 'SIGTERM'] as const) {
    process.once(sig, () => {
      void teardown().finally(() => process.exit(130))
    })
  }

  try {
    // 第 15.3.2 节第 1 步：PostgreSQL 19 + 超级用户准备 zeokeel_admin 与库
    log(`启动 ${PG_IMAGE}（容器 ${container}）`)
    sh('docker', [
      'run',
      '-d',
      '--rm',
      '--name',
      container,
      '-e',
      'POSTGRES_PASSWORD=postgres',
      '-p',
      '127.0.0.1::5432',
      PG_IMAGE,
      '-c',
      'password_encryption=scram-sha-256',
    ])
    // 镜像初始化期间只监听 unix socket；TCP 就绪才是最终实例
    await eventually('PostgreSQL 就绪', 60_000, () => {
      sh('docker', ['exec', container, 'pg_isready', '-U', 'postgres', '-h', '127.0.0.1'])
      return true
    })
    const hostPort = sh('docker', ['port', container, '5432/tcp']).trim().split('\n')[0]?.split(':').pop()
    if (!hostPort) throw new Error('无法取得 PostgreSQL 端口')
    const dbAdminPass = randomBytes(12).toString('hex')
    psql(
      container,
      'postgres',
      "SET password_encryption = 'scram-sha-256'",
      `CREATE ROLE zeokeel_admin LOGIN CREATEROLE BYPASSRLS PASSWORD '${dbAdminPass}'`,
      'CREATE DATABASE zeokeel OWNER zeokeel_admin',
      'GRANT pg_read_all_stats TO zeokeel_admin WITH ADMIN OPTION',
    )

    // v2 外部假服务（第 17.3 节）：模型假服务 fakellm 与外部 HTTP 假服务 extsink。助手开启（第 14.2 节）；
    // 出站请求默认允许回环地址（第 16.6 节、ADR-027）；模型接入参数由需要的用例经 platform.settings.update 写入。
    log('启动 fakellm 与 extsink')
    llm = await startFakeLLM({ apiKey: FAKELLM_API_KEY })
    sink = await startExtSink()

    // 第 2–3 步：KEK 与配置文件
    const kek = join(dir, 'kek')
    writeFileSync(kek, randomBytes(32).toString('base64'), { mode: 0o600 })
    const port = await freePort()
    const base = `http://localhost:${port}`
    const pg = `127.0.0.1:${hostPort}`
    const cfg = join(dir, 'zeokeel.yaml')
    writeFileSync(
      cfg,
      `server:
  listen: "127.0.0.1:${port}"
  public_url: "${base}"
  shutdown_timeout: 5s
database:
  url: "postgres://zeokeel_runtime@${pg}/zeokeel?sslmode=disable"
  runtime_password_file: ${join(dir, 'runtime_pw')}
  migrator_url: "postgres://zeokeel_migrator@${pg}/zeokeel?sslmode=disable"
  migrator_password_file: ${join(dir, 'migrator_pw')}
security:
  kek_file: ${kek}
assistant:
  enabled: true
files:
  local: {dir: ${join(dir, 'files')}}
observability:
  log_level: debug
  log_format: text
`,
      { mode: 0o600 },
    )

    // 第 4 步：zeokeel init（首个管理员）
    const adminPass = `e2e-${randomBytes(9).toString('base64url')}`
    const adminPw = join(dir, 'admin_pw')
    writeFileSync(adminPw, adminPass, { mode: 0o600 })
    // --admin-url 不得包含密码（第 15.3.2 节）：zeokeel_admin 的数据库密码经文件提供
    const adminDbPw = join(dir, 'admin_db_pw')
    writeFileSync(adminDbPw, dbAdminPass, { mode: 0o600 })
    log('zeokeel init')
    sh(bin, [
      'init',
      '--config',
      cfg,
      '--admin-url',
      `postgres://zeokeel_admin@${pg}/zeokeel?sslmode=disable`,
      '--admin-db-password-file',
      adminDbPw,
      '--admin-username',
      ADMIN_USER,
      '--admin-password-file',
      adminPw,
      '--migrator-password-file',
      join(dir, 'migrator_pw'),
      '--runtime-password-file',
      join(dir, 'runtime_pw'),
    ])

    // 第 5 步：zeokeel doctor（只记录，错误项让 serve 之后的用例暴露）
    try {
      log(sh(bin, ['doctor', '--config', cfg]).trim())
    } catch (e) {
      log(`doctor 报告错误项：${(e as { stdout?: string }).stdout ?? String(e)}`)
    }

    // 第 6 步：zeokeel serve（工作目录为仓库根：词典 dict/dict.txt 相对工作目录查找）
    const logFile = join(dir, 'serve.log')
    const out = openSync(logFile, 'a')
    log(`zeokeel serve → ${base}（日志 ${logFile}）`)
    serve = spawn(bin, ['serve', '--config', cfg], { cwd: repoRoot, env: childEnv(), stdio: ['ignore', out, out] })
    await eventually('serve 就绪（/readyz）', 60_000, async () => {
      if (serve?.exitCode !== null) throw new Error(`serve 已退出：\n${readFileSync(logFile, 'utf8').slice(-4000)}`)
      const r = await fetch(`${base}/readyz`)
      return r.status === 200
    })

    process.env.ZEOKEEL_E2E_BASE_URL = base
    process.env.ZEOKEEL_E2E_ADMIN_USER = ADMIN_USER
    process.env.ZEOKEEL_E2E_ADMIN_PASSWORD = adminPass
    process.env.ZEOKEEL_E2E_PG_CONTAINER = container
    process.env.ZEOKEEL_E2E_SERVE_LOG = logFile
    process.env.ZEOKEEL_E2E_FAKELLM_URL = llm.url
    process.env.ZEOKEEL_E2E_EXTSINK_URL = sink.url
    return teardown
  } catch (e) {
    await teardown()
    throw e
  }
}
