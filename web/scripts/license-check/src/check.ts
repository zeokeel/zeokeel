// 前端依赖许可证检查（规格第 2.5 节）：读取 pnpm 锁文件，逐个检查包的 license 字段。
import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'

export type Category = 'allowed' | 'conditional' | 'forbidden' | 'unknown'

const ALLOWED = new Set(['MIT', 'BSD-2-CLAUSE', 'BSD-3-CLAUSE', 'APACHE-2.0', 'ISC', 'POSTGRESQL', 'ZLIB', '0BSD'])
const CONDITIONAL = new Set(['MPL-2.0'])
// 旧写法到 SPDX 的映射
const ALIASES: Record<string, string> = { 'APACHE 2.0': 'APACHE-2.0', APACHE2: 'APACHE-2.0', 'APACHE-2': 'APACHE-2.0' }
const FORBIDDEN = [
  /^A?GPL/,
  /^LGPL/,
  /^SSPL/,
  /^BUSL/,
  /^BSL-1\.1/,
  /^RSAL/,
  /COMMONS-CLAUSE/,
  /-NC(-|$)/,
  /NON-?COMMERCIAL/,
]

const RANK: Record<Category, number> = { allowed: 0, conditional: 1, unknown: 2, forbidden: 3 }

function classifyId(raw: string): Category {
  let id = raw.trim().toUpperCase()
  id = ALIASES[id] ?? id
  // "X WITH exception"：例外只放宽，按基础许可证分类
  id = id.split(/\s+WITH\s+/)[0] ?? id
  if (ALLOWED.has(id)) return 'allowed'
  if (CONDITIONAL.has(id)) return 'conditional'
  if (FORBIDDEN.some((re) => re.test(id))) return 'forbidden'
  return 'unknown'
}

type Token = '(' | ')' | 'AND' | 'OR' | { id: string }

function tokenize(expr: string): Token[] | undefined {
  const out: Token[] = []
  const re = /\s*(\(|\)|[^\s()]+(?:\s+WITH\s+[^\s()]+)?)/giy
  let m: RegExpExecArray | null = re.exec(expr)
  while (m !== null) {
    const t = m[1] ?? ''
    const up = t.toUpperCase()
    if (t === '(' || t === ')') out.push(t)
    else if (up === 'AND' || up === 'OR') out.push(up)
    else out.push({ id: t })
    if (re.lastIndex >= expr.length) break
    m = re.exec(expr)
  }
  return out
}

/** classify 按第 2.5 节对 SPDX 表达式分类：OR 取最宽松的分支，AND 取最严格的分支。 */
export function classify(license: string | undefined): Category {
  if (!license || license.trim() === '') return 'unknown'
  const s = license.trim()
  // 含空格但不是 SPDX 表达式的旧写法（如 "Apache 2.0"）
  if (!/[()]|\s(AND|OR|WITH)\s/i.test(s)) return classifyId(s)
  const tokens = tokenize(s)
  if (!tokens) return 'unknown'
  let pos = 0
  const parseOr = (): Category => {
    let c = parseAnd()
    while (tokens[pos] === 'OR') {
      pos++
      const r = parseAnd()
      if (RANK[r] < RANK[c]) c = r
    }
    return c
  }
  const parseAnd = (): Category => {
    let c = parseAtom()
    while (tokens[pos] === 'AND') {
      pos++
      const r = parseAtom()
      if (RANK[r] > RANK[c]) c = r
    }
    return c
  }
  const parseAtom = (): Category => {
    const t = tokens[pos++]
    if (t === '(') {
      const c = parseOr()
      if (tokens[pos++] !== ')') throw new Error('括号不匹配')
      return c
    }
    if (t !== undefined && typeof t === 'object') {
      // "Commons Clause" 作为附加条款出现时整体禁止
      return classifyId(t.id)
    }
    throw new Error('表达式无效')
  }
  try {
    const c = parseOr()
    return pos === tokens.length ? c : 'unknown'
  } catch {
    return 'unknown'
  }
}

interface PackageJsonLike {
  license?: unknown
  licenses?: unknown
}

/** licenseOf 读取 package.json 的 license 字段（字符串、{type} 对象或旧的 licenses 数组）。 */
export function licenseOf(pkg: PackageJsonLike): string | undefined {
  const typeOf = (v: unknown): string | undefined => {
    if (typeof v === 'string') return v
    if (v !== null && typeof v === 'object' && typeof (v as { type?: unknown }).type === 'string') {
      return (v as { type: string }).type
    }
    return undefined
  }
  const l = typeOf(pkg.license)
  if (l) return l
  if (Array.isArray(pkg.licenses)) {
    const ids = pkg.licenses.map(typeOf).filter((x): x is string => !!x)
    if (ids.length === 1) return ids[0]
    if (ids.length > 1) return `(${ids.join(' OR ')})`
  }
  return undefined
}

export interface LockPackage {
  name: string
  version: string
  /** 只作为可选依赖出现（例如其他平台的二进制包）。 */
  optional?: true
}

const KEY = /^ {2}'?((?:@[^@/\s']+\/)?[^@\s']+)@([^'\s(]+)(?:\([^']*\))?'?:\s*(\{\})?\s*$/

function parseDocument(doc: string): LockPackage[] {
  const out: LockPackage[] = []
  const optional = new Set<string>()
  const required = new Set<string>()
  let section = ''
  let current: string | undefined
  for (const line of doc.split('\n')) {
    if (/^\S/.test(line)) {
      section = line.replace(/:.*$/, '')
      current = undefined
      continue
    }
    const m = KEY.exec(line)
    if (m?.[1] && m[2]) {
      current = `${m[1]}@${m[2]}`
      if (section === 'packages') out.push({ name: m[1], version: m[2] })
      // 同一包的多个快照（不同 peer 组合）中只要有一个非可选，就是必需依赖
      else if (section === 'snapshots') required.add(current)
      continue
    }
    if (section === 'snapshots' && current && /^ {4}optional: true\s*$/.test(line)) {
      required.delete(current)
      optional.add(current)
    }
  }
  return out.map((p) => {
    const k = `${p.name}@${p.version}`
    return optional.has(k) && !required.has(k) ? { ...p, optional: true as const } : p
  })
}

/**
 * parseLockPackages 列出 pnpm 锁文件（v9）packages 段中的每个包。pnpm 12 的锁文件可能含多个 YAML 文档：
 * 记录 packageManager 自身（packageManagerDependencies）的文档不是项目依赖，跳过。
 */
export function parseLockPackages(lockText: string): LockPackage[] {
  return lockText
    .split(/^---\s*$/m)
    .filter((doc) => !/^ {4}packageManagerDependencies:/m.test(doc))
    .flatMap(parseDocument)
}

export interface Problem {
  name: string
  version: string
  license: string | undefined
  category: Category
}

export interface Result {
  ok: boolean
  checked: number
  problems: Problem[]
  /** 本平台未安装的可选依赖（其他平台的二进制包），无法读取 package.json。 */
  skipped: string[]
}

function findPackageJson(root: string, name: string, version: string): string | undefined {
  const store = join(root, 'node_modules', '.pnpm')
  const prefix = `${name.replace('/', '+')}@${version}`
  if (!existsSync(store)) return undefined
  for (const d of readdirSync(store)) {
    if (d === prefix || d.startsWith(`${prefix}_`) || d.startsWith(`${prefix}(`)) {
      const p = join(store, d, 'node_modules', name, 'package.json')
      if (existsSync(p)) return p
    }
  }
  return undefined
}

/**
 * checkLicenses 检查 root 下 pnpm-lock.yaml 中的全部包。
 * root/license-allowlist.json（{"name@version": "理由"}）登记人工审核通过的未知许可证与 MPL-2.0 包；禁止类不能放行。
 */
export function checkLicenses(root: string): Result {
  const pkgs = parseLockPackages(readFileSync(join(root, 'pnpm-lock.yaml'), 'utf8'))
  const allowPath = join(root, 'license-allowlist.json')
  const allow: Record<string, unknown> = existsSync(allowPath) ? JSON.parse(readFileSync(allowPath, 'utf8')) : {}
  const problems: Problem[] = []
  const skipped: string[] = []
  for (const { name, version, optional } of pkgs) {
    const p = findPackageJson(root, name, version)
    if (!p && optional) {
      skipped.push(`${name}@${version}`)
      continue
    }
    const license = p ? licenseOf(JSON.parse(readFileSync(p, 'utf8')) as PackageJsonLike) : undefined
    const category = classify(license)
    if (category === 'allowed') continue
    if (category !== 'forbidden' && Object.hasOwn(allow, `${name}@${version}`)) continue
    problems.push({ name, version, license, category })
  }
  return { ok: problems.length === 0, checked: pkgs.length, problems, skipped }
}
