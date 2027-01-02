// 真实模型办公能力评测（本地/手动）：任务与输入文件取自 OSWorld（xlang-ai/OSWorld，Apache-2.0）的
// libreoffice_writer / calc / impress 任务，原样保留英文指令，只增加“输入在 uploads/、输出另存到 outputs/”的适配。
// 只通过浏览器界面操作（上传、对话、下载），断言以“我的文件”下载到的产物结构为准（不是助理自述）。
//
// 运行：ZEOKEEL_E2E_LIVE_MODEL=1 ZEOKEEL_LIVE_BENCH_FILES=<下载的输入文件目录>，见 README。
import { randomInt } from 'node:crypto'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import type { OoxmlInfo } from '../../support/live.ts'
import {
  celldata,
  downloadWorkspaceFile,
  expectNumber,
  inspectOoxml,
  liveEnabled,
  liveUser,
  loginViaUI,
  newConversation,
  sendMessage,
  uploadInput,
  waitTask,
} from '../../support/live.ts'
import { expect, realTest as test } from '../../support/real.ts'

interface OfficeTask {
  id: string
  title: string
  user: string
  input: string
  output: string
  mime: string
  instruction: string
  check: (info: OoxmlInfo) => void
}

const prompt = (input: string, output: string, instruction: string) =>
  `请用工作区里已上传的文件 uploads/${input} 完成下面的任务，并把结果另存为 outputs/${output}（不要修改原文件）。完成后简短说明做了什么。\n任务：${instruction}`

const tasks: OfficeTask[] = [
  {
    id: 'osworld-calc-0bf05a7d',
    title: '把 Old ID 补零到 7 位写入 New 7 Digit ID',
    user: 'alice',
    input: 'Customers_New_7digit_Id.xlsx',
    output: 'Customers_New_7digit_Id.xlsx',
    mime: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
    instruction:
      "I would like to copy all the numbers in the 'Old ID' column to the 'New 7 Digit Id' column, and pad them with zeros in front, to fill them up to seven digits. Finish the work and don't touch irrelevant regions, even if they are blank.",
    check: (info) => {
      const cells = celldata(info, 'Sheet1')
      const d1 = cells.D1?.v ?? ''
      expect(d1).toContain('New 7 Digit ID')
      let n = 0
      for (let r = 2; r <= 40; r++) {
        const old = cells[`C${r}`]
        if (!old?.v) continue
        const v = Number(old.v)
        if (!Number.isFinite(v)) continue
        n++
        const want = String(Math.trunc(v)).padStart(7, '0')
        const d = cells[`D${r}`]
        if (!d) throw new Error(`第 ${r} 行没有写入 New 7 Digit ID`)
        const byValue = d.v != null && (d.v === want || Number(d.v) === Math.trunc(v))
        const byFormula = d.f != null && /TEXT/i.test(d.f) && d.f.includes(`C${r}`)
        if (!byValue && !byFormula) throw new Error(`第 ${r} 行期望 ${want}，实际 v=${d.v} f=${d.f}`)
      }
      expect(n).toBeGreaterThanOrEqual(20)
    },
  },
  {
    id: 'osworld-calc-1e8df695',
    title: '新增 Profit 列并按周计算 Sales − COGS',
    user: 'bob',
    input: 'WeeklySales.xlsx',
    output: 'WeeklySales.xlsx',
    mime: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
    instruction:
      'Add a new column named "Profit" right next to the \'CGOS\' column and calculate the profit for each week by subtracting "COGS" from "Sales" in that column.',
    check: (info) => {
      const cells = celldata(info, 'Sheet1')
      expect(cells.D1?.v).toBe('Profit')
      for (let r = 2; r <= 11; r++) {
        const want = Number(cells[`B${r}`]?.v ?? NaN) - Number(cells[`C${r}`]?.v ?? NaN)
        expect(Number.isFinite(want)).toBe(true)
        const d = cells[`D${r}`]
        const byValue = d?.v != null && Math.abs(Number(d.v) - want) < 1e-4
        const byFormula = d?.f != null && new RegExp(`^\\s*B${r}\\s*-\\s*C${r}\\s*$`).test(d.f)
        if (!byValue && !byFormula) throw new Error(`第 ${r} 行 Profit 期望 ${want}，实际 v=${d?.v} f=${d?.f}`)
      }
    },
  },
  {
    id: 'osworld-calc-26a8440e',
    title: '新 Sheet2 按月汇总销售额',
    user: 'carol',
    input: 'SalesRep.xlsx',
    output: 'SalesRep.xlsx',
    mime: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
    instruction:
      'Create a table with two column headers ("Month" and "Total") in a new sheet named "Sheet2" to show the total sales for all months.',
    check: (info) => {
      const src = celldata(info, 'Sheet1')
      const cells = celldata(info, 'Sheet2')
      expect(cells.A1?.v).toBe('Month')
      expect(cells.B1?.v).toBe('Total')
      const months = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun']
      for (let i = 0; i < months.length; i++) {
        const r = i + 2
        expect(cells[`A${r}`]?.v).toBe(months[i])
        let sum = 0
        for (let x = 2; x <= 11; x++) sum += Number(src[`${'BCDEFG'[i]}${x}`]?.v ?? 0)
        expectNumber(cells, `B${r}`, sum, months[i] ?? '')
      }
    },
  },
  {
    id: 'osworld-calc-42e0a640',
    title: '新 Sheet2 汇总 Revenue 与 Total Expenses',
    user: 'dave',
    input: 'NetIncome.xlsx',
    output: 'NetIncome.xlsx',
    mime: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
    instruction:
      'Compute the sum of "Revenue" and "Total Expenses" and put the results under two columns named "Total Revenue" and "Total Expenses" of a new sheet (Sheet2).',
    check: (info) => {
      const src = celldata(info, 'Sheet1')
      const cells = celldata(info, 'Sheet2')
      expect(cells.A1?.v).toBe('Total Revenue')
      expect(cells.B1?.v).toBe('Total Expenses')
      let rev = 0
      let exp = 0
      for (let r = 2; r <= 20; r++) {
        rev += Number(src[`A${r}`]?.v ?? 0)
        exp += Number(src[`B${r}`]?.v ?? 0)
      }
      expectNumber(cells, 'A2', rev, 'Total Revenue')
      expectNumber(cells, 'B2', exp, 'Total Expenses')
    },
  },
  {
    id: 'osworld-writer-d53ff5ee',
    title: '文档内全部大写字母改为小写',
    user: 'erin',
    input: 'presentation_instruction_2023_Feb.docx',
    output: 'presentation_instruction_2023_Feb.docx',
    mime: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
    instruction:
      'I am currently engaged in text processing and require assistance in converting all uppercase text to lowercase within my document. This precision is critical for maintaining consistent and accurate data records.',
    check: (info) => {
      const texts = [
        ...(info.paragraphs ?? []).map((p) => p.text),
        ...(info.tables ?? []).flatMap((t) => t.rows.flat()),
      ]
      expect(texts.join('')).toContain('presentation instruction')
      const upper = texts.filter((t) => /[A-Z]/.test(t))
      expect(upper, `仍含大写：${upper.slice(0, 3).join(' | ')}`).toEqual([])
    },
  },
  {
    id: 'osworld-writer-936321ce',
    title: '逗号分隔文本转成表格',
    user: 'mgr',
    input: 'Graphemes_Sound_Letter_Patterns.docx',
    output: 'Graphemes_Sound_Letter_Patterns.docx',
    mime: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
    instruction: 'Could you help me convert the text separated by commas to a table?',
    check: (info) => {
      const tables = info.tables ?? []
      const target = tables.find(
        (t) =>
          t.rows.length === 5 &&
          t.rows.every((r) => r.length === 4) &&
          (t.rows[0]?.[0] ?? '').includes('Sound-Letter Pattern') &&
          (t.rows[0]?.[1] ?? '').trim().startsWith('Grapheme'),
      )
      if (!target) {
        throw new Error(
          `没有找到 5×4 的表（首行应为 Sound-Letter Pattern / Grapheme / Example Grapheme / Example Word），实际表：${tables
            .map((t) => `${t.rows.length}×${t.rows[0]?.length ?? 0}`)
            .join(', ')}`,
        )
      }
      expect(target.rows[1]?.[0]).toContain('1 letter making 1 sound')
      expect(target.rows[4]?.[0]).toContain('4 letters making 1 sound')
    },
  },
  {
    id: 'osworld-writer-0b17a146',
    title: '把 H2O 的 2 设为下标',
    user: 'alice',
    input: 'H2O_Factsheet_WA.docx',
    output: 'H2O_Factsheet_WA.docx',
    mime: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
    instruction: 'Help me change the 2 in "H2O" to a subscript.',
    check: (info) => {
      let sub2 = 0
      let h2o = 0
      for (const p of info.paragraphs ?? []) {
        if (!p.text.includes('H2O')) continue
        h2o++
        // 把 run 拼回字符级，确认每个 "H2O" 的 '2' 来自 vertAlign=subscript 的 run
        let full = ''
        const sub = new Set<number>()
        for (const r of p.runs) {
          const start = full.length
          full += r.text
          if (r.vertAlign === 'subscript') for (let i = start; i < full.length; i++) sub.add(i)
        }
        for (const m of full.matchAll(/H2O/g)) {
          if (m.index != null && sub.has(m.index + 1)) sub2++
        }
      }
      expect(h2o).toBeGreaterThan(0)
      expect(sub2, '至少要把第一处 H2O 的 2 变成下标').toBeGreaterThan(0)
    },
  },
  {
    id: 'osworld-impress-39be0d19',
    title: 'Features 页插入 5 行 2 列表格',
    user: 'bob',
    input: '41_3.pptx',
    output: '41_3.pptx',
    mime: 'application/vnd.openxmlformats-officedocument.presentationml.presentation',
    instruction: 'In the "Features" slide, insert a table with 5 rows and 2 columns.',
    check: (info) => {
      const slide = (info.slides ?? []).find((s) => s.shapes.some((sh) => sh.text.trim() === 'Features'))
      if (!slide) throw new Error('找不到标题为 Features 的幻灯片')
      const table = slide.tables.find((t) => t.rows.length === 5 && t.rows.every((r) => r.length === 2))
      if (!table) {
        throw new Error(
          `Features 页没有 5×2 表格，实际：${slide.tables.map((t) => `${t.rows.length}×${t.rows[0]?.length ?? 0}`).join(', ') || '无表格'}`,
        )
      }
    },
  },
  {
    id: 'osworld-impress-9cf05d24',
    title: '第 1 页设置绿色背景',
    user: 'carol',
    input: '214_9.pptx',
    output: '214_9.pptx',
    mime: 'application/vnd.openxmlformats-officedocument.presentationml.presentation',
    instruction: 'Move to slide 1 and give it a green background color.',
    check: (info) => {
      const slide = info.slides?.[0]
      if (!slide) throw new Error('没有第 1 页')
      const bg = slide.bg ?? ''
      const m = /^([0-9a-fA-F]{6})$/.exec(bg)
      if (!m) throw new Error(`第 1 页背景不是纯色：${bg || '未设置'}`)
      const hex = m[1] ?? ''
      const r = parseInt(hex.slice(0, 2), 16)
      const g = parseInt(hex.slice(2, 4), 16)
      const b = parseInt(hex.slice(4, 6), 16)
      if (!(g > r && g > b && g > 80)) throw new Error(`第 1 页背景不是绿色：${hex}`)
    },
  },
  {
    id: 'osworld-impress-2b94c692',
    title: '第 2 页图片移到右侧',
    user: 'dave',
    input: '201_6.pptx',
    output: '201_6.pptx',
    mime: 'application/vnd.openxmlformats-officedocument.presentationml.presentation',
    instruction: 'Move the image to the right side on Slide 2.',
    check: (info) => {
      const slide = info.slides?.[1]
      if (!slide) throw new Error('没有第 2 页')
      const pic = slide.pics[0]
      if (!pic || pic.x == null || pic.cx == null) throw new Error('第 2 页没有图片或缺少位置信息')
      const w = info.slideSize?.cx ?? 0
      if (w <= 0) throw new Error('缺少幻灯片宽度')
      if (pic.x + pic.cx / 2 <= w / 2) throw new Error(`图片中心不在右半页：x=${pic.x} cx=${pic.cx} slideW=${w}`)
    },
  },
]

test.describe('真实模型办公评测（OSWorld 适配）', () => {
  test.describe.configure({ mode: 'parallel' })
  const dir = process.env.ZEOKEEL_LIVE_BENCH_FILES ?? fileURLToPath(new URL('../../fixtures/office-bench', import.meta.url))

  for (const t of tasks) {
    test(`${t.id}：${t.title} @real`, async ({ page, baseURL }) => {
      test.skip(!liveEnabled, '需要 ZEOKEEL_E2E_LIVE_MODEL=1（真实模型已配置的本地部署）')
      const user = liveUser(t.user)
      test.skip(!user, `缺少测试账号 ${t.user}（.env）`)
      if (!user) return
      test.setTimeout(660_000)
      void baseURL
      // 每次运行用唯一文件名，避免重名被平台改名为 "X (1).xlsx" 与上一轮产物混淆
      const uid = `${Date.now().toString(36).slice(-6)}${randomInt(1000)}`
      const uploadName = t.input.replace(/(\.[^.]+)$/, `-${uid}$1`)
      const outputName = t.output.replace(/(\.[^.]+)$/, `-${uid}$1`)
      await loginViaUI(page, user)
      await newConversation(page)
      await uploadInput(page, join(dir, t.input), uploadName, t.mime)
      await sendMessage(page, prompt(uploadName, outputName, t.instruction))
      await waitTask(page, t.id)
      // 任务完成后工作区由沙箱同步回宿主有数秒延迟；若下载到的还是旧版本（例如最后一行尚未落盘），
      // 稍等后重新从“我的文件”下载再验一次，避免把同步延迟误判为模型失败。
      let lastErr: unknown
      // 沙箱工作区回传宿主可能需要数十秒：多次重新打开“我的文件”下载并校验，直到产物稳定为正确版本。
      for (let attempt = 0; attempt < 7; attempt++) {
        await page.waitForTimeout(10_000)
        const saved = await downloadWorkspaceFile(page, `outputs/${outputName}`, test.info().outputDir)
        const info = inspectOoxml(saved)
        try {
          t.check(info)
          lastErr = undefined
          break
        } catch (e) {
          lastErr = e
        }
      }
      if (lastErr) throw lastErr
    })
  }
})
