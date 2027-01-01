// 真实模型界面评测的共享操作：只通过浏览器界面（登录、输入、点击、上传、下载）驱动。
import { execFileSync } from 'node:child_process'
import { mkdirSync, readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import type { APIRequestContext, Download, Locator, Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { LoginPage } from '../pages/index.ts'

export const liveEnabled = process.env.ZEOKEEL_E2E_LIVE_MODEL === '1'

export interface LiveUser {
  username: string
  password: string
}

/** 测试账号来自 .env（脚本不打印密码）；缺失时调用方应 test.skip。 */
export function liveUser(name: string): LiveUser | undefined {
  const username = process.env[`ZEOKEEL_EVAL_USER_${name.toUpperCase()}`]
  const password = process.env[`ZEOKEEL_EVAL_USER_${name.toUpperCase()}_PASSWORD`]
  return username && password ? { username, password } : undefined
}

export async function loginViaUI(page: Page, user: LiveUser, next = '/assistant'): Promise<void> {
  await page.setViewportSize({ width: 1440, height: 900 })
  await new LoginPage(page).goto(next)
  await new LoginPage(page).login(user.username, user.password)
  await expect(page.locator('[data-zk="assistant-input"]')).toBeVisible({ timeout: 30_000 })
}

export async function newConversation(page: Page): Promise<void> {
  await page.goto('/assistant')
  await expect(page.locator('[data-zk="assistant-input"]')).toBeVisible({ timeout: 30_000 })
}

export async function sendMessage(page: Page, text: string): Promise<void> {
  await page.locator('[data-zk="assistant-input"]').fill(text)
  await page.locator('[data-action="assistant-send"]').click()
}

export async function uploadInput(page: Page, path: string, name: string, mimeType: string): Promise<void> {
  await page.locator('[data-zk="assistant-upload-input"]').setInputFiles({ name, mimeType, buffer: readFileSync(path) })
  await expect(
    page.locator('[data-zk="assistant-attachment"][data-status="done"]').filter({ hasText: name }),
  ).toBeVisible({ timeout: 60_000 })
}

/** 任务卡若向用户提问，用界面回答框回复（不问细节，按助理判断完成）。 */
async function answerQuestions(page: Page): Promise<boolean> {
  const card = page.locator('[data-zk="answer-card"]').first()
  if ((await card.count()) === 0 || !(await card.isVisible())) return false
  // 命令审批卡（approve_bash_*）不自动放行：那是外部内容导致的命令审批，评测里不允许替人批准
  const command = card.locator('[data-zk="answer-command"]')
  if ((await command.count()) > 0 && (await command.first().isVisible())) return false
  const inputs = card.locator('[data-zk="answer-question"] input')
  const n = await inputs.count()
  for (let i = 0; i < n; i++) await inputs.nth(i).fill('请按你的判断直接完成，不要再提问。')
  await card.locator('[data-action="answer-submit"]').click()
  return true
}

/**
 * 等当前任务完成并返回助理最后一条文字（chat-assistant 或 chat-result）。
 * 通过界面的处理过程状态（data-zk="chat-process" data-status）与流式状态判断，不调用服务端 API。
 */
export async function waitTask(page: Page, label: string, timeout = 600_000): Promise<string> {
  const deadline = Date.now() + timeout
  let last = ''
  let lastStatus = ''
  let stable = 0
  let answers = 0
  while (Date.now() < deadline) {
    if (answers < 5 && (await answerQuestions(page))) {
      answers++
      await page.waitForTimeout(500)
      continue
    }
    const failed = page.locator('[data-zk="assistant-failed-card"]')
    const blocked = page.locator('[data-zk="assistant-blocked-card"]')
    if ((await failed.count()) > 0 && (await failed.first().isVisible())) {
      throw new Error(`任务失败（${label}）：${(await failed.first().innerText()).slice(0, 500)}`)
    }
    if ((await blocked.count()) > 0 && (await blocked.first().isVisible())) {
      throw new Error(`任务阻塞（${label}）：${(await blocked.first().innerText()).slice(0, 500)}`)
    }
    const processes = page.locator('[data-zk="chat-process"]')
    const pcount = await processes.count()
    const status = pcount > 0 ? ((await processes.last().getAttribute('data-status')) ?? '') : ''
    const bubbles = page.locator('[data-zk="chat-assistant"], [data-zk="chat-result"]')
    const bcount = await bubbles.count()
    const text = bcount > 0 ? (await bubbles.last().innerText()).trim() : ''
    const caret = await page.locator('[data-zk="chat-assistant-caret"]').count()
    const thinking = await page.locator('[data-zk="assistant-thinking"]').count()
    const terminal = status === 'done' || (pcount === 0 && bcount > 0 && caret === 0 && thinking === 0 && text !== '')
    if (terminal && caret === 0 && thinking === 0 && text !== '') {
      if (text === last && status === lastStatus) {
        stable++
        if (stable >= 2) return text
      } else {
        stable = 0
        last = text
        lastStatus = status
      }
    } else {
      stable = 0
      last = text
      lastStatus = status
    }
    await page.waitForTimeout(500)
  }
  throw new Error(`等待任务完成超时（${label}）：最后内容：${last.slice(0, 500)}`)
}

/** 从“我的文件”界面下载指定路径的文件到本地目录，返回本地路径（验证产物用）。 */
export async function downloadWorkspaceFile(page: Page, path: string, destDir: string): Promise<string> {
  const row = page
    .locator('[data-zk="files-table"] tr')
    .filter({ has: page.locator(`[data-path="${path}"]`) })
    .first()
  // 沙箱工作区同步到宿主有延迟：文件可能晚几秒才出现在“我的文件”，必要时刷新页面重查（最多 90 秒）
  const deadline = Date.now() + 90_000
  for (;;) {
    await page.goto('/assistant/files')
    await expect(page.locator('[data-zk="assistant-files-page"]')).toBeVisible({ timeout: 30_000 })
    await page.waitForTimeout(800)
    if ((await row.count()) > 0 && (await row.first().isVisible())) break
    if (Date.now() > deadline) {
      throw new Error(`“我的文件”里没有找到 ${path}（已等待并刷新 90 秒）`)
    }
    await page.waitForTimeout(2500)
  }
  const [download] = await Promise.all([
    page.waitForEvent('download', { timeout: 30_000 }),
    row.locator('[data-action="files-download"]').click(),
  ])
  mkdirSync(destDir, { recursive: true })
  const saved = `${destDir}/${path.replaceAll('/', '_')}`
  await saveDownload(download, saved)
  return saved
}

async function saveDownload(download: Download, path: string): Promise<void> {
  await download.saveAs(path)
}

export interface OoxmlCell {
  v: string | null
  f: string | null
}
export interface OoxmlSheet {
  name: string
  cells: Record<string, OoxmlCell>
}
export interface OoxmlRun {
  text: string
  vertAlign: string | null
  sz: string | null
}
export interface OoxmlParagraph {
  text: string
  runs: OoxmlRun[]
}
export interface OoxmlTable {
  name?: string
  rows: string[][]
}
export interface OoxmlShape {
  name: string
  text: string
  x: number | null
  y: number | null
  cx: number | null
  cy: number | null
}
export interface OoxmlSlide {
  index: number
  bg: string | null
  shapes: OoxmlShape[]
  tables: OoxmlTable[]
  pics: OoxmlShape[]
}
export interface OoxmlInfo {
  kind: 'xlsx' | 'docx' | 'pptx'
  sheets?: OoxmlSheet[]
  paragraphs?: OoxmlParagraph[]
  tables?: OoxmlTable[]
  slideSize?: { cx: number; cy: number } | null
  slides?: OoxmlSlide[]
}

export function inspectOoxml(path: string): OoxmlInfo {
  const script = fileURLToPath(new URL('./ooxml_inspect.py', import.meta.url))
  const out = execFileSync(process.env.ZEOKEEL_PYTHON ?? 'python3', [script, path], {
    encoding: 'utf8',
    maxBuffer: 32 << 20,
  })
  return JSON.parse(out) as OoxmlInfo
}

export function celldata(info: OoxmlInfo, sheetName: string): Record<string, OoxmlCell> {
  const sh = info.sheets?.find((s) => s.name === sheetName)
  if (!sh) throw new Error(`找不到工作表 ${sheetName}，实际：${(info.sheets ?? []).map((s) => s.name).join(', ')}`)
  return sh.cells
}

export function numCell(cells: Record<string, OoxmlCell>, ref: string): number {
  const c = cells[ref]
  if (!c || c.v == null) throw new Error(`单元格 ${ref} 没有缓存值（formula=${c?.f ?? ''}）`)
  const n = Number(c.v)
  if (!Number.isFinite(n)) throw new Error(`单元格 ${ref} 不是数字：${c.v}`)
  return n
}

/** 断言 xlsx 单元格等于期望数字（或公式文本匹配），返回诊断信息。 */
export function expectNumber(
  cells: Record<string, OoxmlCell>,
  ref: string,
  expected: number,
  label: string,
  tol = 1e-6,
): void {
  const c = cells[ref]
  if (!c) throw new Error(`${label}：${ref} 为空`)
  if (c.v != null && Number.isFinite(Number(c.v)) && Math.abs(Number(c.v) - expected) <= tol) return
  throw new Error(`${label}：${ref} 期望 ${expected}，实际 v=${c.v} f=${c.f}`)
}

export type { APIRequestContext, Locator }
