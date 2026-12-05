// Golden fixtures for third_party/schemastery, produced with the published
// @deepseek-ai/schemastery build.
// Run from the repository root:
//   node third_party/schemastery/testdata/gen_golden.mjs > third_party/schemastery/testdata/golden.json
const { default: Schema } = await import(new URL('../../../frontend/node_modules/@deepseek-ai/schemastery/lib/index.mjs', import.meta.url).href)

const schemas = {
  string: () => Schema.string(),
  stringDefault: () => Schema.string().default('a').description('desc'),
  required: () => Schema.string().required(),
  number: () => Schema.number().min(1).max(10),
  natural: () => Schema.natural(),
  percent: () => Schema.percent(),
  step: () => Schema.number().step(0.1),
  boolean: () => Schema.boolean().default(true),
  const: () => Schema.const('x'),
  constNum: () => Schema.const(3),
  pattern: () => Schema.string().pattern(/^a+$/i),
  array: () => Schema.array(Schema.number()).min(1),
  arrayCtor: () => Schema.array(String),
  dict: () => Schema.dict(Schema.boolean()),
  tuple: () => Schema.tuple([Schema.string(), Schema.number()]),
  object: () => Schema.object({
    host: Schema.string().default('127.0.0.1').description('bind address'),
    port: Schema.natural().max(65535).default(3080),
    secret: Schema.string().role('secret').hidden(),
    nested: Schema.object({ a: Schema.boolean().required(), b: Schema.array(Schema.string()) }).collapse(),
  }),
  union: () => Schema.union(['a', 'b', Schema.number()]),
  intersect: () => Schema.intersect([Schema.object({ a: Schema.string() }), Schema.object({ b: Schema.number().default(1) })]),
  transformPreserve: () => Schema.date(),
  regExp: () => Schema.regExp('i'),
  bitset: () => Schema.bitset({ a: 1, b: 2, c: 4 }),
  any: () => Schema.any(),
  never: () => Schema.never(),
  volatile: () => Schema.object({ key: Schema.string().role('secret').volatile(), model: Schema.string().default('m').volatile() }),
  badges: () => Schema.string().deprecated().experimental().link('https://x').comment('c').disabled(),
  loose: () => Schema.number().max(3).default(2).loose(),
  i18n: () => Schema.object({ a: Schema.string().description('A'), b: Schema.array(Schema.string()) }).i18n({ zh: { $description: '根', a: '甲', b: { $description: '乙' } }, en: { a: 'A!' } }),
  dictKey: () => Schema.dict(Schema.number(), Schema.union(['x', 'y'])),
  lazy: () => { const node = Schema.object({ name: Schema.string(), children: Schema.array(Schema.lazy(() => node)) }); return node },
}

const inputs = {
  string: ['x', 1, null, undefined, {}],
  stringDefault: [undefined, 'b', 2],
  required: [undefined, 'ok', ''],
  number: [5, 0, 11, '5', null],
  natural: [3, -1, 1.5, 0],
  percent: [0.5, 0.25, 1.5, 0.333],
  step: [0.3, 0.35, 1.2],
  boolean: [undefined, false, 'yes'],
  const: ['x', 'y'],
  constNum: [3, 4],
  pattern: ['aAa', 'b'],
  array: [[1, 2], [], ['a'], 'x'],
  arrayCtor: [['a'], [null], [1]],
  dict: [{ a: true }, { a: 1 }, []],
  tuple: [['a', 1, 'extra'], ['a', 'b'], []],
  object: [{}, { port: 8080, extra: 1 }, { port: -1 }, { nested: { a: true, b: ['x', 2] } }, { nested: {} }, 'x', null],
  union: ['a', 'c', 3, true, { z: 1 }],
  intersect: [{ a: 'x' }, { a: 1 }, {}],
  bitset: [3, ['a', 'c'], [1], 'x', 0],
  any: [{ a: 1 }],
  never: [null, 1],
  volatile: [{ key: 'k' }, { key: 1 }],
  badges: ['x'],
  loose: [5, 1, 'z'],
  i18n: [{ a: 'x' }],
  dictKey: [{ x: 1, y: 2 }, { z: 1 }],
  lazy: [{ name: 'a', children: [{ name: 'b', children: [] }] }, { name: 'a', children: [{ name: 1 }] }],
}

const out = {}
for (const [name, build] of Object.entries(schemas)) {
  const schema = build()
  const json = JSON.parse(JSON.stringify(schema))
  const cases = []
  for (const input of inputs[name] ?? []) {
    const data = structuredClone(input)
    try {
      let value = schema(data)
      const plain = JSON.parse(JSON.stringify(value, (k, v) => (v && typeof v === 'object' && typeof v.get === 'function' && Object.isFrozen(v)) ? { $volatile: v.get() ?? null } : v) ?? 'null')
      cases.push({ input: input === undefined ? '$undefined' : input, output: value === undefined ? '$undefined' : plain })
    } catch (e) {
      cases.push({ input: input === undefined ? '$undefined' : input, error: e.message })
    }
  }
  out[name] = { json, string: schema.toString(), cases }
}
process.stdout.write(JSON.stringify(out, null, 1) + '\n')
