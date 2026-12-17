// cel-js 与 cel-go 的语义对齐（规格第 5.15.2 节 "函数语义补充"）。
// cel-js 内置的重载不可替换，因此在执行器外层处理：
// 1. 拒绝未启用的扩展函数（ext.Strings 等）；
// 2. 原表达式类型检查失败时，做语法改写后重试（cel-js 不支持的 has() 目标、空列表字面量上的宏）；
// 3. 类型检查通过后，把语义与 cel-go 不同的运算改写为调用平台内部函数（整数溢出、字符串码点比较、时间戳范围）；
//    操作数为 dyn 时由内部函数在运行时判断，非 int / string 值交给 cel-js 的标准语义。
// 另外，超出 int64 的整数字面量在编译期拒绝。
// 改写后的 AST 用 cel-js 的 serialize 还原为源码再编译；没有改写的表达式原样编译。
import { type ASTNode, Environment, serialize } from '@marcbachmann/cel-js'

interface Node {
  op: string
  args: unknown
  checkedType?: { name?: string }
  start?: number
}

const isNode = (n: unknown): n is Node => n !== null && typeof n === 'object' && 'op' in n && 'args' in n
const typeOf = (n: unknown): string | undefined => (isNode(n) ? n.checkedType?.name : undefined)
const call = (name: string, args: unknown[], like?: Node): Node =>
  like?.checkedType
    ? { op: 'call', args: [name, args], checkedType: like.checkedType }
    : { op: 'call', args: [name, args] }
const value = (v: unknown): Node => ({ op: 'value', args: v })

/** 平台内部函数名前缀；用户表达式中不得使用。 */
const RESERVED = '__zeokeel_'
const TS = 'google.protobuf.Timestamp'
const MIN_INT = -(2n ** 63n)
const MAX_INT = 2n ** 63n - 1n
// cel-go 的时间戳范围：0001-01-01T00:00:00Z 至 9999-12-31T23:59:59.999999999Z
const MIN_TS_MS = -62_135_596_800_000
const MAX_TS_MS = 253_402_300_799_999

/** cel-js 内置、但规格未启用的扩展函数（成员调用形式）：ext.Strings 与 bytes 扩展。 */
const EXTENSION_METHODS = new Set([
  'lowerAscii',
  'upperAscii',
  'trim',
  'indexOf',
  'lastIndexOf',
  'substring',
  'split',
  'join',
  'replace',
  'format',
  'charAt',
  'reverse',
  'quote',
  'json',
  'hex',
  'base64',
  'string',
  'at',
])
const MACROS = new Set(['all', 'exists', 'exists_one', 'map', 'filter'])
const ORDERING = new Set(['<', '<=', '>', '>='])
const ORDERING_FN: Readonly<Record<string, string>> = { '<': 'lt', '<=': 'le', '>': 'gt', '>=': 'ge' }

function walk(n: unknown, visit: (n: Node) => string | undefined): string | undefined {
  if (Array.isArray(n)) {
    for (const x of n) {
      const r = walk(x, visit)
      if (r) return r
    }
    return undefined
  }
  if (!isNode(n)) return undefined
  const r = visit(n)
  if (r) return r
  return n.op === 'value' || n.op === 'id' ? undefined : walk(n.args, visit)
}

/** 自底向上改写；rule 返回 undefined 表示不改写该节点。 */
function rewrite(root: unknown, rule: (n: Node) => Node | undefined): { node: unknown; changed: boolean } {
  let changed = false
  const mapArgs = (a: unknown): unknown => {
    if (Array.isArray(a)) return a.map(mapArgs)
    return isNode(a) ? mapNode(a) : a
  }
  const mapNode = (n: Node): Node => {
    const cur: Node =
      n.op === 'value' || n.op === 'id' ? n : { op: n.op, args: mapArgs(n.args), checkedType: n.checkedType ?? {} }
    const r = rule(cur)
    if (r) changed = true
    return r ?? cur
  }
  const node = mapArgs(root)
  return { node, changed }
}

function unsupported(ast: unknown): string | undefined {
  return walk(ast, (n) => {
    if (n.op === 'id' && typeof n.args === 'string' && n.args.startsWith(RESERVED)) return `未定义的标识符 ${n.args}`
    if ((n.op === 'call' || n.op === 'rcall') && Array.isArray(n.args)) {
      const name = n.args[0] as string
      if (name.startsWith(RESERVED)) return `未定义的函数 ${name}`
      if (n.op === 'rcall' && EXTENSION_METHODS.has(name))
        return `函数 ${name} 未启用（只启用 CEL 标准库，第 5.15.2 节）`
    }
    return undefined
  })
}

// cel-js 接受 2^63 等超出 int64 的整数字面量；cel-go 只允许紧跟负号的 9223372036854775808
function intLiteralOutOfRange(n: unknown, src: string): string | undefined {
  if (Array.isArray(n)) {
    for (const x of n) {
      const r = intLiteralOutOfRange(x, src)
      if (r) return r
    }
    return undefined
  }
  if (!isNode(n)) return undefined
  if (n.op === 'value') {
    return typeof n.args === 'bigint' && n.args > MAX_INT ? `整数字面量超出 int64 范围：${n.args}` : undefined
  }
  if (n.op === 'id') return undefined
  const lit = n.args
  if (n.op === '-_' && isNode(lit) && lit.op === 'value' && typeof lit.args === 'bigint') {
    // 负号与字面量之间只有空白时才是负数字面量（cel-go 语法 literal: MINUS? NUM_INT）
    const between = src.slice((n.start ?? 0) + 1, lit.start ?? 0)
    if (between.trim() === '') return -lit.args < MIN_INT ? `整数字面量超出 int64 范围：-${lit.args}` : undefined
  }
  return intLiteralOutOfRange(n.args, src)
}

// 语法改写（类型检查前）：cel-js 只接受以变量开头的 has() 目标；空列表字面量上的宏在 cel-js 中类型推断失败
function syntacticRule(n: Node): Node | undefined {
  if (n.op === 'call' && Array.isArray(n.args) && n.args[0] === 'has') {
    const sel = (n.args[1] as unknown[])[0]
    if (!isNode(sel) || sel.op !== '.') return undefined
    let root: unknown = sel
    while (isNode(root) && (root.op === '.' || root.op === '.?')) root = (root.args as unknown[])[0]
    if (isNode(root) && root.op === 'id') return undefined
    const [target, field] = sel.args as [unknown, string]
    return call(`${RESERVED}has`, [target, value(field)])
  }
  if (n.op === 'rcall' && Array.isArray(n.args) && MACROS.has(n.args[0] as string)) {
    const target = n.args[1]
    if (isNode(target) && target.op === 'list' && Array.isArray(target.args) && target.args.length === 0) {
      return { op: 'rcall', args: [n.args[0], call('dyn', [target]), n.args[2]] }
    }
  }
  return undefined
}

// 语义改写（类型检查后，依据 checkedType）
function semanticRule(n: Node): Node | undefined {
  const t = n.checkedType?.name
  const a = n.args as unknown[]
  switch (n.op) {
    case '-_':
      // 字面量的负号（如 -9223372036854775808）保持不变
      if (!isNode(n.args) || n.args.op === 'value') return undefined
      if (t === 'int') return call(`${RESERVED}neg`, [n.args], n)
      return t === 'dyn' ? call(`${RESERVED}neg_dyn`, [n.args], n) : undefined
    case '/':
      if (t === 'int') return call(`${RESERVED}div`, a, n)
      return t === 'dyn' ? call(`${RESERVED}div_dyn`, a, n) : undefined
    case '%':
      if (t === 'int') return call(`${RESERVED}mod`, a, n)
      return t === 'dyn' ? call(`${RESERVED}mod_dyn`, a, n) : undefined
    case '+':
    case '-':
      return t === TS ? call(`${RESERVED}ts`, [n], n) : undefined
    case 'call':
      if (a[0] === 'int' && (a[1] as unknown[]).length === 1 && typeOf((a[1] as unknown[])[0]) === 'double') {
        return call(`${RESERVED}int`, a[1] as unknown[], n)
      }
      return undefined
  }
  if (ORDERING.has(n.op)) {
    const [l, r] = [typeOf(a[0]), typeOf(a[1])]
    const ok = (x: string | undefined) => x === 'string' || x === 'dyn'
    if ((l === 'string' || r === 'string') && ok(l) && ok(r)) {
      return { op: n.op, args: [call(`${RESERVED}strcmp`, [a[0], a[1]]), value(0n)], checkedType: n.checkedType ?? {} }
    }
    // 两侧都是 dyn：运行时判断，字符串按码点比较，其他类型交给 cel-js 的标准比较
    if (l === 'dyn' && r === 'dyn') return call(`${RESERVED}${ORDERING_FN[n.op]}`, [a[0], a[1]], n)
  }
  return undefined
}

function checkInt(v: bigint): bigint {
  if (v > MAX_INT || v < MIN_INT) throw new RangeError('整数溢出')
  return v
}

function intDiv(x: bigint, y: bigint): bigint {
  if (y === 0n) throw new RangeError('除以零')
  return checkInt(x / y)
}

function intMod(x: bigint, y: bigint): bigint {
  if (y === 0n) throw new RangeError('对零取模')
  // cel-go：MIN_INT % -1 视为溢出
  if (x === MIN_INT && y === -1n) throw new RangeError('整数溢出')
  return x % y
}

// dyn 操作数不是 int / string 时，用只声明 a、b 两个 dyn 变量的环境按 cel-js 标准语义求值
const fallbackEnv = new Environment({ enableOptionalTypes: true })
  .registerVariable('a', 'dyn')
  .registerVariable('b', 'dyn')
const fallback = Object.fromEntries(
  ['-a', 'a / b', 'a % b', 'a < b', 'a <= b', 'a > b', 'a >= b'].map((e) => [e, fallbackEnv.parse(e)]),
) as Record<string, (ctx: Record<string, unknown>) => unknown>
const std = (expr: string, a: unknown, b?: unknown): unknown => (fallback[expr] as (c: object) => unknown)({ a, b })

function orderingDyn(op: string, test: (c: number) => boolean) {
  return (a: unknown, b: unknown): unknown =>
    typeof a === 'string' && typeof b === 'string' ? test(compareCodePoints(a, b)) : std(`a ${op} b`, a, b)
}

/** compareCodePoints 按 Unicode 码点比较两个字符串（CEL 规范；JS 默认按 UTF-16 码元）。 */
export function compareCodePoints(a: string, b: string): number {
  const n = Math.min(a.length, b.length)
  for (let i = 0; i < n; i++) {
    const x = a.codePointAt(i) ?? 0
    const y = b.codePointAt(i) ?? 0
    if (x !== y) return x < y ? -1 : 1
    if (x > 0xffff) i++
  }
  return a.length === b.length ? 0 : a.length < b.length ? -1 : 1
}

function hasField(v: unknown, key: string): boolean {
  if (v instanceof Map) return v.get(key) !== undefined
  if (v !== null && typeof v === 'object' && !Array.isArray(v)) {
    return Object.hasOwn(v, key) && (v as Record<string, unknown>)[key] !== undefined
  }
  throw new TypeError('has()：目标不是消息或 map')
}

/** registerCompat 注册改写后的表达式使用的平台内部函数，以及 cel-js 缺少的标准重载 int(timestamp)。 */
export function registerCompat(env: Environment): Environment {
  return env
    .registerFunction(`${RESERVED}neg(int): int`, (x: bigint) => checkInt(-x))
    .registerFunction(`${RESERVED}div(int, int): int`, intDiv)
    .registerFunction(`${RESERVED}mod(int, int): int`, intMod)
    .registerFunction(`${RESERVED}neg_dyn(dyn): dyn`, (x: unknown) =>
      typeof x === 'bigint' ? checkInt(-x) : std('-a', x),
    )
    .registerFunction(`${RESERVED}div_dyn(dyn, dyn): dyn`, (x: unknown, y: unknown) =>
      typeof x === 'bigint' && typeof y === 'bigint' ? intDiv(x, y) : std('a / b', x, y),
    )
    .registerFunction(`${RESERVED}mod_dyn(dyn, dyn): dyn`, (x: unknown, y: unknown) =>
      typeof x === 'bigint' && typeof y === 'bigint' ? intMod(x, y) : std('a % b', x, y),
    )
    .registerFunction(
      `${RESERVED}lt(dyn, dyn): bool`,
      orderingDyn('<', (c) => c < 0),
    )
    .registerFunction(
      `${RESERVED}le(dyn, dyn): bool`,
      orderingDyn('<=', (c) => c <= 0),
    )
    .registerFunction(
      `${RESERVED}gt(dyn, dyn): bool`,
      orderingDyn('>', (c) => c > 0),
    )
    .registerFunction(
      `${RESERVED}ge(dyn, dyn): bool`,
      orderingDyn('>=', (c) => c >= 0),
    )
    .registerFunction(`${RESERVED}int(double): int`, (x: number) => {
      // int64 的范围是 [-2^63, 2^63)；2^63 本身可精确表示为 double，但超出范围
      if (!Number.isFinite(x) || x >= 2 ** 63 || x < -(2 ** 63)) throw new RangeError('int()：整数溢出')
      return BigInt(Math.trunc(x))
    })
    .registerFunction(`${RESERVED}strcmp(string, string): int`, (a: string, b: string) =>
      BigInt(compareCodePoints(a, b)),
    )
    .registerFunction(`${RESERVED}ts(${TS}): ${TS}`, (d: Date) => {
      const ms = d.getTime()
      if (!(ms >= MIN_TS_MS && ms <= MAX_TS_MS)) throw new RangeError('时间戳超出范围')
      return d
    })
    .registerFunction(`${RESERVED}has(dyn, string): bool`, hasField)
    .registerFunction(`int(${TS}): int`, (d: Date) => BigInt(Math.floor(d.getTime() / 1000)))
}

export interface CompileOptions {
  /** 消息类型名 → 字段集（has() 对未声明字段在编译期报错）。 */
  fieldsOf?: (typeName: string) => ReadonlySet<string> | undefined
  /** 对类型检查后的 AST 做附加检查，返回错误消息。 */
  extraCheck?: (ast: unknown) => string | undefined
}

export type Compiled =
  | { ok: true; type?: string; run: (ctx: Record<string, unknown>) => unknown }
  | { ok: false; error: string }

// serialize 把增补平面字符写成 UTF-16 代理对转义，cel-js 的解析器不接受；改写为 \UXXXXXXXX
const SURROGATE_PAIR = /(?<!\\)((?:\\\\)*)\\u(d[89ab][0-9a-f]{2})\\u(d[c-f][0-9a-f]{2})/gi
function toSource(ast: unknown): string {
  return serialize(ast as ASTNode).replace(SURROGATE_PAIR, (_m, pre: string, hi: string, lo: string) => {
    const cp = String.fromCharCode(Number.parseInt(hi, 16), Number.parseInt(lo, 16)).codePointAt(0) ?? 0
    return `${pre}\\U${cp.toString(16).padStart(8, '0')}`
  })
}

const message = (e: unknown): string =>
  e instanceof Error ? e.message : typeof e === 'string' ? e : String((e as { message?: unknown })?.message ?? e)

const CACHE_LIMIT = 256

/** createCompiler 返回带缓存的编译函数（env 须已调用 registerCompat）。 */
export function createCompiler(env: Environment, o: CompileOptions = {}): (expr: string) => Compiled {
  const cache = new Map<string, Compiled>()
  const compileOnce = (expr: string): Compiled => {
    let parsed: ReturnType<Environment['parse']>
    try {
      parsed = env.parse(expr)
    } catch (e) {
      return { ok: false, error: message(e) }
    }
    const bad = intLiteralOutOfRange(parsed.ast, expr) ?? unsupported(parsed.ast)
    if (bad) return { ok: false, error: bad }
    let r = parsed.check()
    if (!r.valid) {
      const original = r
      const pre = rewrite(parsed.ast, syntacticRule)
      if (pre.changed) {
        try {
          const p2 = env.parse(toSource(pre.node))
          const r2 = p2.check()
          if (r2.valid) {
            parsed = p2
            r = r2
          }
        } catch {
          // 改写后仍失败时报告原表达式的错误
        }
      }
      if (!r.valid) return { ok: false, error: message(original.error ?? '表达式无效') }
    }
    const extra = o.extraCheck?.(parsed.ast) ?? unknownHasTarget(parsed.ast, o.fieldsOf)
    if (extra) return { ok: false, error: extra }
    const post = rewrite(parsed.ast, semanticRule)
    if (post.changed) {
      const src = toSource(post.node)
      const p3 = env.parse(src)
      const r3 = p3.check()
      if (!r3.valid) return { ok: false, error: `内部改写失败：${message(r3.error)}（${src}）` }
      parsed = p3
    }
    return r.type === undefined ? { ok: true, run: parsed } : { ok: true, type: r.type, run: parsed }
  }
  return (expr) => {
    let c = cache.get(expr)
    if (!c) {
      c = compileOnce(expr)
      if (cache.size >= CACHE_LIMIT) cache.clear()
      cache.set(expr, c)
    }
    return c
  }
}

// 改写后的 has()：目标为已知消息类型时，字段必须已声明
function unknownHasTarget(ast: unknown, fieldsOf: CompileOptions['fieldsOf']): string | undefined {
  if (!fieldsOf) return undefined
  return walk(ast, (n) => {
    if (n.op !== 'call' || !Array.isArray(n.args) || n.args[0] !== `${RESERVED}has`) return undefined
    const [target, field] = n.args[1] as [unknown, Node]
    const t = typeOf(target)
    const fields = t ? fieldsOf(t) : undefined
    return fields && !fields.has(field.args as string) ? `未定义的字段 ${t}.${String(field.args)}` : undefined
  })
}
