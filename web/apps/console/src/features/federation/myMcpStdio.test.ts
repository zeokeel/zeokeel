import { describe, expect, it } from 'vitest'
import type { PersonalMcpServer, StdioInfo } from './myMcp.ts'
import { serverStatus } from './myMcp.ts'
import {
  emptyStdioDraft,
  envObject,
  mergeParsedEnv,
  offlineList,
  stdioAddArgs,
  stdioDraftFromServer,
  stdioErrors,
  stdioFailKeys,
  stdioRunText,
  stdioUpdateArgs,
} from './myMcpStdio.ts'

const stdioServer = (o: Partial<PersonalMcpServer> = {}): PersonalMcpServer => ({
  id: 's1',
  title: '文件助手',
  url: '',
  transport: 'stdio',
  enabled: true,
  authSet: false,
  headerNames: [],
  toolPrefix: 'mcp__files__',
  toolCount: 3,
  tools: [],
  createdAt: '2026-12-16T09:00:00Z',
  updatedAt: '2026-12-16T09:00:00Z',
  stdio: {
    kind: 'npm',
    commandLine: 'npx -y @acme/files /mnt/workspace',
    package: '@acme/files',
    envNames: ['API_KEY'],
    installState: 'ready',
    running: false,
    installDir: '/mnt/workspace/.zeokeel/mcp/files',
    offline: [],
    timeoutSec: 60,
    needsInstall: true,
  },
  ...o,
})

describe('在电脑环境里运行的连接：表单（ADR-413）', () => {
  it('必填与环境变量名校验', () => {
    const d = emptyStdioDraft()
    expect(stdioErrors(d)).toEqual({ input: 'myMcp.stdio.err.input' })
    d.input = 'npx -y @acme/files'
    d.env = [{ name: '1BAD', value: 'x' }]
    expect(stdioErrors(d).env).toBe('myMcp.stdio.err.env')
    d.env = [
      { name: 'A', value: '1' },
      { name: 'A', value: '2' },
    ]
    expect(stdioErrors(d).env).toBe('myMcp.stdio.err.env')
    d.env = [{ name: '', value: '' }]
    expect(stdioErrors(d)).toEqual({})
  })

  it('环境变量：空行忽略；编辑时已保存且没改的值发 null（保留原值）', () => {
    expect(
      envObject([
        { name: ' TOKEN ', value: 'abc' },
        { name: '', value: '' },
      ]),
    ).toEqual({ TOKEN: 'abc' })
    expect(
      envObject([
        { name: 'API_KEY', value: '', keep: true },
        { name: 'B', value: '2' },
      ]),
    ).toEqual({
      API_KEY: null,
      B: '2',
    })
    expect(envObject([{ name: 'zeokeel_x', value: '1' }])).toBeNull()
  })

  it('离线安装包：一行一个，去空白与重复', () => {
    expect(offlineList(' uploads/a.tgz \n\nuploads/a.tgz\nuploads/b.whl')).toEqual(['uploads/a.tgz', 'uploads/b.whl'])
  })

  it('粘贴片段识别出的环境变量并入表格，不覆盖员工已填的', () => {
    const rows = mergeParsedEnv([{ name: 'A', value: 'mine' }], { A: 'x', B: 'y' })
    expect(rows).toEqual([
      { name: 'A', value: 'mine' },
      { name: 'B', value: 'y' },
    ])
    expect(mergeParsedEnv([{ name: '', value: '' }], { B: 'y' })).toEqual([{ name: 'B', value: 'y' }])
  })

  it('添加参数', () => {
    const d = emptyStdioDraft()
    d.title = ' 文件 '
    d.input = 'npx -y @acme/files'
    d.env = [{ name: 'K', value: 'v' }]
    d.offline = 'uploads/files.tgz'
    d.timeoutSec = 120
    expect(stdioAddArgs(d)).toEqual({
      title: '文件',
      input: 'npx -y @acme/files',
      env: { K: 'v' },
      offline: ['uploads/files.tgz'],
      timeoutSec: 120,
    })
    const bare = emptyStdioDraft()
    bare.input = 'my-mcp'
    expect(stdioAddArgs(bare)).toEqual({ input: 'my-mcp' })
  })

  it('修改：从连接带出命令与变量名（值不回显）；只发变化的部分', () => {
    const s = stdioServer()
    const d = stdioDraftFromServer(s)
    expect(d.input).toBe('npx -y @acme/files /mnt/workspace')
    expect(d.env).toEqual([{ name: 'API_KEY', value: '', keep: true }])
    expect(stdioUpdateArgs(d, s)).toEqual({ id: 's1', env: { API_KEY: null } })
    d.input = 'npx -y @acme/files2'
    d.env = [{ name: 'API_KEY', value: 'new' }]
    expect(stdioUpdateArgs(d, s)).toEqual({ id: 's1', input: 'npx -y @acme/files2', env: { API_KEY: 'new' } })
  })

  it('状态：安装中 / 安装失败 / 可用', () => {
    const base = stdioServer()
    const st = base.stdio as StdioInfo
    expect(serverStatus(base, true)).toBe('ok')
    expect(serverStatus(stdioServer({ stdio: { ...st, installState: 'installing' } }), true)).toBe('installing')
    expect(
      serverStatus(stdioServer({ stdio: { ...st, installState: 'failed' }, lastError: '找不到这个包' }), true),
    ).toBe('error')
  })

  it('失败文案：需要安装的说"没有装好"，不需要安装的（直接运行已有程序）说"没能启动"', () => {
    const st = stdioServer().stdio as StdioInfo
    expect(stdioFailKeys({ ...st, needsInstall: true })).toEqual({
      label: 'myMcp.stdio.installFailed',
      title: 'myMcp.stdio.failedTitle',
    })
    expect(stdioFailKeys({ ...st, needsInstall: false })).toEqual({
      label: 'myMcp.stdio.startFailed',
      title: 'myMcp.stdio.startFailedTitle',
    })
  })

  it('运行情况文字', () => {
    const s = stdioServer().stdio as StdioInfo
    expect(stdioRunText({ ...s, running: true, lastStartedAt: '2026-12-16T09:00:00Z' })).toEqual({
      key: 'myMcp.stdio.running',
      at: '2026-12-16T09:00:00Z',
    })
    expect(stdioRunText({ ...s, lastStartedAt: '2026-12-16T08:00:00Z', lastExit: '电脑环境空闲回收时关闭' })).toEqual({
      key: 'myMcp.stdio.stopped',
      at: '2026-12-16T08:00:00Z',
      exit: '电脑环境空闲回收时关闭',
    })
    expect(stdioRunText(s)).toEqual({ key: 'myMcp.stdio.neverStarted' })
  })
})
