// Playwright 端到端测试（规格第 17.1 节、第 17.3 节、第 17.4 节：Chromium，每次合并运行）。
//
// 两个项目（另有生成模板库截图的 shots 项目，只在 SHOTS=1 时加入：pnpm shots）：
//   mock：静态服务器托管构建好的前端（internal/web/dist，带第 16.2 节的安全响应头），/api/call 等后端接口
//         由 page.route 模拟。用例标记 @mock。
//   real：真实后端。baseURL 取自 ZEOKEEL_E2E_BASE_URL；未设置但 ZEOKEEL_E2E_BIN 指向的二进制存在时，
//         globalSetup 用 docker 的 postgres:19.0 执行 init + serve 并设置该变量。两者都没有时用例跳过。用例标记 @real。
//
// 环境变量：
//   ZEOKEEL_E2E_MOCK_URL   mock 项目的 baseURL（默认由 webServer 启动的静态服务器 http://127.0.0.1:4317）
//   ZEOKEEL_E2E_BASE_URL   real 项目的 baseURL（已有部署时直接使用）
//   ZEOKEEL_E2E_BIN        zeokeel 二进制路径（globalSetup 用它启动真实后端）
//   ZEOKEEL_E2E_DIST       前端构建目录（默认 <仓库>/internal/web/dist）
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { defineConfig, devices } from '@playwright/test'
import { pruneRunDirs } from './support/outdirs.ts'

const here = fileURLToPath(new URL('.', import.meta.url))
const mockPort = Number(process.env.ZEOKEEL_E2E_MOCK_PORT ?? 4317)
const mockURL = process.env.ZEOKEEL_E2E_MOCK_URL ?? `http://127.0.0.1:${mockPort}`
// 视觉回归基线不进 git：默认写到被忽略的 .visual-snapshots/，或由 ZEOKEEL_VISUAL_SNAPSHOT_DIR 指向外部基线目录。
const visualSnapshotDir = process.env.ZEOKEEL_VISUAL_SNAPSHOT_DIR ?? join(here, '.visual-snapshots')
if (process.argv.some((a) => a === '--update-snapshots' || a === '-u')) {
  process.env.ZEOKEEL_VISUAL_UPDATE = '1'
}

// 每次运行用自己的输出目录：Playwright 在运行开始时清空 outputDir，同一台机器上并行的另一次运行若共用 test-results，
// 会删掉本次运行正在写的 trace（曾表现为 browserContext.close: ENOENT …/.playwright-artifacts-0/traces/…）。
// worker 继承主进程的环境变量，因此同一次运行内的目录一致。
// 主进程（尚未设置运行 ID）顺带清理旧的运行目录，只保留最近 5 次（失败运行的 trace 便于事后查看）。
const fresh = !process.env.ZEOKEEL_E2E_RUN_ID
process.env.ZEOKEEL_E2E_RUN_ID ??= `${Date.now().toString(36)}-${process.pid}`
const outputDir = join(here, 'test-results', process.env.ZEOKEEL_E2E_RUN_ID)
if (fresh) pruneRunDirs(join(here, 'test-results'), process.env.ZEOKEEL_E2E_RUN_ID, 5)

const chromium = {
  ...devices['Desktop Chrome'],
  locale: 'zh-CN',
  timezoneId: 'Asia/Shanghai',
}

export default defineConfig({
  testDir: './tests',
  outputDir,
  snapshotPathTemplate: `${visualSnapshotDir}/{arg}{-projectName}{-snapshotSuffix}{ext}`,
  globalSetup: './support/global-setup.ts',
  timeout: 60_000,
  expect: { timeout: 10_000 },
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
  use: {
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
    actionTimeout: 10_000,
  },
  projects: [
    {
      name: 'mock',
      testDir: './tests/mock',
      grep: /@mock/,
      fullyParallel: true,
      use: { ...chromium, baseURL: mockURL },
    },
    // 模板库截图生成（不是测试，只在 SHOTS=1 时加入，即 pnpm shots；第 14.8.1 节、ADR-026）：真实后端
    ...(process.env.SHOTS === '1'
      ? [
          {
            name: 'shots',
            testDir: './tests/shots',
            grep: /@shots/,
            workers: 1,
            // 独立的输出目录、不录 trace：不与同时运行的其他 Playwright 用例争用 test-results
            outputDir: join(tmpdir(), 'zeokeel-shots-results'),
            use: {
              ...chromium,
              viewport: { width: 1280, height: 800 },
              deviceScaleFactor: 1,
              trace: 'off' as const,
              screenshot: 'off' as const,
            },
          },
        ]
      : []),
    {
      name: 'real',
      testDir: './tests/real',
      grep: /@real/,
      // 真实后端是同一个部署：用例按顺序执行，后面的路径复用前面建好的应用与用户
      fullyParallel: false,
      workers: 1,
      // baseURL 在 globalSetup 之后才确定，由 support/real.ts 的 fixture 在运行时读取 ZEOKEEL_E2E_BASE_URL
      use: { ...chromium },
    },
  ],
  // shots 项目不需要 mock 静态服务器
  webServer:
    process.env.ZEOKEEL_E2E_MOCK_URL || process.env.SHOTS === '1'
      ? undefined
      : {
          command: `node ${here}scripts/static-server.mjs`,
          url: `${mockURL}/healthz`,
          // 不复用已有服务器：残留的旧进程可能带着过期的 CSP
          reuseExistingServer: false,
          env: { ZEOKEEL_E2E_MOCK_PORT: String(mockPort) },
          timeout: 30_000,
        },
})
