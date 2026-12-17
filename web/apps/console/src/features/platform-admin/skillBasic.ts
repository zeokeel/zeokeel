// 技能的业务表单（U6，ADR-370）：管理员填写 "技能名称、什么时候用、怎么做、可以使用的操作"，
// 平台生成技能定义（YAML）；直接编辑 YAML 只作为高级选项。
// 只认本模块自己生成的格式：编辑时能原样还原的用业务表单打开，否则（手写、含步骤等结构化字段）只能在高级选项里改。

export interface SkillBasic {
  title: string
  when: string
  prompt: string
  capabilities: string[]
}

/** 默认的 API 版本；与部署不一致时，保存失败的提示里带正确值，表单会自动改用它重试（apiVersionFromError）。 */
export const DEFAULT_SKILL_API_VERSION = 'paas.example.com/v1'

const q = (s: string) => JSON.stringify(s)

export function buildSkillSpec(name: string, b: SkillBasic, apiVersion: string): string {
  const prompt = b.prompt.trim()
  const body = prompt
    .split(/\r?\n/)
    .map((l) => (l.trim() === '' ? '' : `    ${l.replace(/\s+$/, '')}`))
    .join('\n')
  return [
    `apiVersion: ${apiVersion}`,
    'kind: Skill',
    'metadata:',
    `  name: ${name}`,
    `  title: ${q(b.title.trim())}`,
    'spec:',
    `  when: ${q(b.when.trim())}`,
    `  capabilities: [${b.capabilities.map(q).join(', ')}]`,
    '  prompt: |-',
    body,
    '',
  ].join('\n')
}

const STR = '("(?:[^"\\\\]|\\\\.)*")'
const FORMAT = new RegExp(
  `^apiVersion: (\\S+)\\nkind: Skill\\nmetadata:\\n  name: ([a-z][a-z0-9_-]*)\\n  title: ${STR}\\nspec:\\n  when: ${STR}\\n  capabilities: (\\[.*\\])\\n  prompt: \\|-\\n((?:(?:    .*)?\\n)*)$`,
)

/** 定义 → 业务表单；不是本模块生成的格式（或还原后不一致）时返回 undefined。 */
export function parseSkillBasic(spec: string): { basic: SkillBasic; apiVersion: string; name: string } | undefined {
  const m = FORMAT.exec(spec.replace(/\r\n/g, '\n'))
  if (!m) return undefined
  try {
    const [, apiVersion = '', name = '', title, when, caps, body = ''] = m
    const capabilities = JSON.parse(caps ?? '[]') as unknown
    if (!Array.isArray(capabilities) || !capabilities.every((c) => typeof c === 'string')) return undefined
    const basic: SkillBasic = {
      title: JSON.parse(title ?? '""') as string,
      when: JSON.parse(when ?? '""') as string,
      prompt: body
        .replace(/\n$/, '')
        .split('\n')
        .map((l) => l.replace(/^ {4}/, ''))
        .join('\n'),
      capabilities: capabilities as string[],
    }
    return buildSkillSpec(name, basic, apiVersion) === spec.replace(/\r\n/g, '\n')
      ? { basic, apiVersion, name }
      : undefined
  } catch {
    return undefined
  }
}

export function skillBasicProblems(b: SkillBasic): Partial<Record<'title' | 'when' | 'prompt', true>> {
  const out: Partial<Record<'title' | 'when' | 'prompt', true>> = {}
  if (!b.title.trim()) out.title = true
  if (!b.when.trim()) out.when = true
  if (!b.prompt.trim()) out.prompt = true
  return out
}

/** 新建时自动生成的英文标识（小写字母开头，只含小写字母、数字与 -）。 */
export function newSkillName(now = new Date()): string {
  const rand = Math.floor(Math.random() * 36 ** 3)
    .toString(36)
    .padStart(3, '0')
  return `skill-${now.getTime().toString(36)}${rand}`
}

/** 服务端 "spec.apiVersion 必须是 X（…）" 的提示里取出正确的 API 版本。 */
export function apiVersionFromError(message: string): string | undefined {
  return /apiVersion 必须是 ([^\s（(]+)/.exec(message)?.[1]
}
