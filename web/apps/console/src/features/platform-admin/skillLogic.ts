// Skill 的只读解析与校验（第 20.4.4 节）：/me/skills 详情与 /admin/skills 表单共用。
// 这里只解析 YAML 文本用于展示与编辑提示，不执行 Skill 内容；权威校验在后端（platform.skill.create/update）。

/** Skill 名称规则（与后端 validateSkillName 一致）：小写字母开头，小写字母/数字/-/_，1–64 字符。 */
export const SKILL_NAME_RE = /^[a-z][a-z0-9_-]{0,63}$/

export function validSkillName(name: string): boolean {
  return SKILL_NAME_RE.test(name.trim())
}

export type SkillSubjectTypeKey = 'user' | 'group' | 'department' | 'other'

/** 分发主体的业务化类型：未知类型归 other，不直接展示原始枚举值。 */
export function subjectTypeKey(type: string | undefined): SkillSubjectTypeKey {
  return type === 'user' || type === 'group' || type === 'department' ? type : 'other'
}

export interface ParsedSkillSpec {
  /** spec.capabilities（只读展示为标签/文本；不执行）。 */
  capabilities: string[]
  /** spec.when（适用场景）。 */
  when?: string
  /** spec.resources（参考资源）。 */
  resources: string[]
}

/** 去掉 YAML 行内注释（未加引号且 # 前有空白的部分）。 */
function stripYamlComment(value: string): string {
  let single = false
  let double = false
  for (let i = 0; i < value.length; i++) {
    const c = value[i]
    if (c === "'" && !double) single = !single
    else if (c === '"' && !single) double = !double
    else if (c === '#' && !single && !double && (i === 0 || /\s/.test(value[i - 1] ?? ''))) {
      return value.slice(0, i).trimEnd()
    }
  }
  return value.trim()
}

/** 去掉 YAML 标量两端的引号（单引号 / 双引号）。 */
function unquoteYaml(value: string): string {
  const s = value.trim()
  if (s.length >= 2 && ((s.startsWith('"') && s.endsWith('"')) || (s.startsWith("'") && s.endsWith("'")))) {
    return s.slice(1, -1)
  }
  return s
}

/** 按逗号拆分（引号内的逗号不拆），用于内联 `[a, b]` 列表。 */
function splitInline(inner: string): string[] {
  const out: string[] = []
  let cur = ''
  let quote: string | null = null
  for (const ch of inner) {
    if (quote) {
      if (ch === quote) quote = null
      else cur += ch
    } else if (ch === '"' || ch === "'") {
      quote = ch
    } else if (ch === ',') {
      out.push(cur)
      cur = ''
    } else {
      cur += ch
    }
  }
  out.push(cur)
  return out
}

function parseInlineList(value: string): string[] {
  const s = value.trim()
  if (s.startsWith('[')) {
    const end = s.lastIndexOf(']')
    const inner = end > 0 ? s.slice(1, end) : s.slice(1)
    return splitInline(inner)
      .map((x) => unquoteYaml(x))
      .filter((x) => x !== '')
  }
  return s === '' ? [] : [unquoteYaml(s)]
}

interface KeyLine {
  index: number
  indent: number
  rest: string
}

/** 找到某个键的首次出现（顶格的 `key:` 或缩进在 spec 下的 `  key:`）；只匹配整词键。 */
function findKeyLine(lines: readonly string[], key: string): KeyLine | undefined {
  const re = new RegExp(`^(\\s*)${key}\\s*:\\s*(.*)$`)
  for (let i = 0; i < lines.length; i++) {
    const m = re.exec(lines[i] ?? '')
    if (!m) continue
    return { index: i, indent: (m[1] ?? '').length, rest: stripYamlComment(m[2] ?? '') }
  }
  return undefined
}

/** 解析列表键（capabilities / resources）：支持内联 `[a, b]` 与逐行 `- item`，忽略注释与空行。 */
function parseListKey(lines: readonly string[], key: string): string[] {
  const found = findKeyLine(lines, key)
  if (!found) return []
  if (found.rest !== '') return parseInlineList(found.rest)
  const out: string[] = []
  for (let j = found.index + 1; j < lines.length; j++) {
    const raw = lines[j] ?? ''
    const trimmed = raw.trim()
    if (trimmed === '' || trimmed.startsWith('#')) continue
    const item = /^(\s*)-\s*(.*)$/.exec(raw)
    if (!item) break
    const itemIndent = (item[1] ?? '').length
    if (itemIndent < found.indent) break
    const value = unquoteYaml(stripYamlComment(item[2] ?? ''))
    if (value !== '') out.push(value)
  }
  return out
}

/** 解析标量或块文本键（when）：支持内联值、行内注释与 `|` / `>` 块文本。 */
function parseTextKey(lines: readonly string[], key: string): string | undefined {
  const found = findKeyLine(lines, key)
  if (!found) return undefined
  if (found.rest !== '' && !/^[|>][+-]?$/.test(found.rest)) {
    const value = unquoteYaml(found.rest)
    return value === '' ? undefined : value
  }
  const collected: string[] = []
  for (let j = found.index + 1; j < lines.length; j++) {
    const raw = lines[j] ?? ''
    if (raw.trim() === '') {
      collected.push('')
      continue
    }
    const indent = raw.length - raw.trimStart().length
    if (indent <= found.indent) break
    collected.push(raw.trim())
  }
  const joined = collected.join(' ').replace(/\s+/g, ' ').trim()
  return joined === '' ? undefined : joined
}

/**
 * 解析 Skill spec（YAML 原文）中用于只读展示的字段：capabilities / when / resources。
 * 这是轻量解析（只认 `key:` 行、内联/块列表与块文本），不做完整 YAML 校验；非权威校验由后端负责。
 */
export function parseSkillSpec(spec: string): ParsedSkillSpec {
  const lines = spec.split(/\r?\n/)
  const capabilities = parseListKey(lines, 'capabilities')
  const resources = parseListKey(lines, 'resources')
  const when = parseTextKey(lines, 'when')
  return { capabilities, ...(when ? { when } : {}), resources }
}

/** 新建 Skill 时的示例 YAML（默认值先行）；apiVersion 若与部署 API 组不一致，后端校验会给出正确值。 */
export function skillSpecTemplate(name: string): string {
  const safe = validSkillName(name) ? name.trim() : 'my-skill'
  return `apiVersion: paas.example.com/v1
kind: Skill
metadata:
  name: ${safe}
  title:
    zh: 示例技能
    en: Example Skill
spec:
  when: 用户需要……时使用
  capabilities: []
  prompt: |
    在这里写清助手的角色、步骤与注意事项。
`
}
