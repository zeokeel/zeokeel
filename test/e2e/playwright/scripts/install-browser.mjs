// 安装 Playwright 的 Chromium（CI 与本地首次运行）。下载可能较慢或中断：失败时退避重试。
import { spawnSync } from 'node:child_process'

const attempts = Number(process.env.ZEOKEEL_E2E_INSTALL_ATTEMPTS ?? 5)
// 无头模式只需要 chromium-headless-shell（体积约为完整 Chromium 的一半）；--full 时安装完整 Chromium（有头调试）
const args = [
  'exec',
  'playwright',
  'install',
  ...(process.argv.includes('--with-deps') ? ['--with-deps'] : []),
  ...(process.argv.includes('--full') ? [] : ['--only-shell']),
  'chromium',
]

for (let i = 1; i <= attempts; i++) {
  console.log(`安装 Chromium（第 ${i}/${attempts} 次）`)
  const r = spawnSync('pnpm', args, {
    stdio: 'inherit',
    env: { ...process.env, PLAYWRIGHT_DOWNLOAD_CONNECTION_TIMEOUT: '120000' },
  })
  if (r.status === 0) process.exit(0)
  const wait = Math.min(60, 5 * 2 ** (i - 1))
  console.warn(`安装失败（退出码 ${r.status}），${wait} 秒后重试`)
  await new Promise((ok) => setTimeout(ok, wait * 1000))
}
console.error('Chromium 安装失败')
process.exit(1)
