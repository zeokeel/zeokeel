/** 一行差异。 */
export type DiffLine =
  | { op: 'equal'; text: string; oldNo: number; newNo: number }
  | { op: 'del'; text: string; oldNo: number }
  | { op: 'add'; text: string; newNo: number }

export type DiffRow = DiffLine | { op: 'skip'; count: number }

const lines = (s: string | undefined): string[] => {
  if (s === undefined || s === '') return []
  return s.replace(/\r\n?/g, '\n').replace(/\n$/, '').split('\n')
}

/** 按行比较两段 YAML（LCS）；资源文本通常只有几十到几百行。 */
export function lineDiff(before: string | undefined, after: string | undefined): DiffLine[] {
  const a = lines(before)
  const b = lines(after)
  const n = a.length
  const m = b.length
  // lcs[i][j] = a[i..] 与 b[j..] 的最长公共子序列长度
  const lcs = Array.from({ length: n + 1 }, () => new Uint32Array(m + 1))
  for (let i = n - 1; i >= 0; i--) {
    const row = lcs[i] as Uint32Array
    const next = lcs[i + 1] as Uint32Array
    for (let j = m - 1; j >= 0; j--) {
      row[j] = a[i] === b[j] ? (next[j + 1] as number) + 1 : Math.max(next[j] as number, row[j + 1] as number)
    }
  }
  const L = (i: number, j: number) => (lcs[i] as Uint32Array)[j] as number
  const out: DiffLine[] = []
  let i = 0
  let j = 0
  while (i < n || j < m) {
    if (i < n && j < m && a[i] === b[j]) {
      out.push({ op: 'equal', text: a[i] as string, oldNo: i + 1, newNo: j + 1 })
      i++
      j++
    } else if (i < n && (j >= m || L(i + 1, j) >= L(i, j + 1))) {
      // 同等长度时先删后增：同一位置的修改显示为 "- 旧行 / + 新行"
      out.push({ op: 'del', text: a[i] as string, oldNo: i + 1 })
      i++
    } else {
      out.push({ op: 'add', text: b[j] as string, newNo: j + 1 })
      j++
    }
  }
  return out
}

/** 把距离变更超过 context 行的相同行折叠为 skip。 */
export function collapseDiff(diff: readonly DiffLine[], context = 3): DiffRow[] {
  const keep = diff.map(() => false)
  diff.forEach((l, k) => {
    if (l.op === 'equal') return
    for (let x = Math.max(0, k - context); x <= Math.min(diff.length - 1, k + context); x++) keep[x] = true
  })
  const out: DiffRow[] = []
  let skipped = 0
  diff.forEach((l, k) => {
    if (keep[k]) {
      if (skipped > 0) out.push({ op: 'skip', count: skipped })
      skipped = 0
      out.push(l)
    } else skipped++
  })
  if (skipped > 0) out.push({ op: 'skip', count: skipped })
  return out
}
