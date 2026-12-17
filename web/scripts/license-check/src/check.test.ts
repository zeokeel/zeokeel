import { mkdirSync, mkdtempSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import { checkLicenses, classify, licenseOf, parseLockPackages } from './check.ts'

describe('classify（第 2.5 节）', () => {
  it.each(['MIT', 'BSD-2-Clause', 'BSD-3-Clause', 'Apache-2.0', 'ISC', 'PostgreSQL', 'Zlib', '0BSD'])(
    '%s 允许',
    (l) => {
      expect(classify(l)).toBe('allowed')
    },
  )

  it.each([
    'GPL-3.0',
    'GPL-2.0-only',
    'LGPL-2.1-or-later',
    'AGPL-3.0',
    'SSPL-1.0',
    'BUSL-1.1',
    'RSAL',
    'CC-BY-NC-4.0',
    'MIT AND Commons-Clause',
  ])('%s 禁止', (l) => {
    expect(classify(l)).toBe('forbidden')
  })

  it('MPL-2.0 有条件允许', () => {
    expect(classify('MPL-2.0')).toBe('conditional')
  })

  it.each([undefined, '', 'UNLICENSED', 'SEE LICENSE IN LICENSE.md', 'CC-BY-4.0', 'WTFPL'])('%s 未知', (l) => {
    expect(classify(l)).toBe('unknown')
  })

  it('SPDX 表达式：OR 取最宽松，AND 取最严格', () => {
    expect(classify('(MIT OR Apache-2.0)')).toBe('allowed')
    expect(classify('(MIT OR GPL-3.0)')).toBe('allowed')
    expect(classify('MIT AND ISC')).toBe('allowed')
    expect(classify('(MIT AND GPL-2.0)')).toBe('forbidden')
    expect(classify('MIT AND MPL-2.0')).toBe('conditional')
    expect(classify('(Apache-2.0 AND (MIT OR GPL-3.0))')).toBe('allowed')
    expect(classify('Apache-2.0 WITH LLVM-exception')).toBe('allowed')
  })

  it('大小写与旧写法', () => {
    expect(classify('mit')).toBe('allowed')
    expect(classify('Apache 2.0')).toBe('allowed')
    expect(classify('BSD')).toBe('unknown')
  })
})

describe('licenseOf', () => {
  it('读取 license 字段的各种形式', () => {
    expect(licenseOf({ license: 'MIT' })).toBe('MIT')
    expect(licenseOf({ license: { type: 'ISC' } })).toBe('ISC')
    expect(licenseOf({ licenses: [{ type: 'MIT' }, { type: 'Apache-2.0' }] })).toBe('(MIT OR Apache-2.0)')
    expect(licenseOf({})).toBeUndefined()
  })
})

const lock = `lockfileVersion: '9.0'

settings:
  autoInstallPeers: true

importers:

  .:
    devDependencies:
      foo:
        specifier: 1.0.0
        version: 1.0.0

packages:

  '@scope/bar@2.1.0':
    resolution: {integrity: sha512-x}

  foo@1.0.0:
    resolution: {integrity: sha512-y}
    engines: {node: '>=18'}

  peer-dep@3.0.0:
    resolution: {integrity: sha512-z}

snapshots:

  '@scope/bar@2.1.0': {}

  foo@1.0.0: {}

  peer-dep@3.0.0(foo@1.0.0): {}
`

describe('parseLockPackages', () => {
  it('列出 packages 段的每个包', () => {
    expect(parseLockPackages(lock)).toEqual([
      { name: '@scope/bar', version: '2.1.0' },
      { name: 'foo', version: '1.0.0' },
      { name: 'peer-dep', version: '3.0.0' },
    ])
  })

  it('没有 packages 段时为空', () => {
    expect(parseLockPackages("lockfileVersion: '9.0'\n")).toEqual([])
  })
})

function fakeWorkspace(pkgs: Record<string, { dir: string; json: unknown }>, allowlist?: unknown): string {
  const root = mkdtempSync(join(tmpdir(), 'lic-'))
  writeFileSync(join(root, 'pnpm-lock.yaml'), lock)
  for (const [name, p] of Object.entries(pkgs)) {
    const d = join(root, 'node_modules', '.pnpm', p.dir, 'node_modules', name)
    mkdirSync(d, { recursive: true })
    writeFileSync(join(d, 'package.json'), JSON.stringify(p.json))
  }
  if (allowlist) writeFileSync(join(root, 'license-allowlist.json'), JSON.stringify(allowlist))
  return root
}

describe('checkLicenses', () => {
  it('全部允许时通过', () => {
    const root = fakeWorkspace({
      '@scope/bar': { dir: '@scope+bar@2.1.0', json: { license: 'MIT' } },
      foo: { dir: 'foo@1.0.0', json: { license: 'ISC' } },
      'peer-dep': { dir: 'peer-dep@3.0.0_foo@1.0.0', json: { license: 'Apache-2.0' } },
    })
    const r = checkLicenses(root)
    expect(r.problems).toEqual([])
    expect(r.checked).toBe(3)
    expect(r.ok).toBe(true)
  })

  it('禁止、未知、MPL 与缺失的包都报告', () => {
    const root = fakeWorkspace({
      '@scope/bar': { dir: '@scope+bar@2.1.0', json: { license: 'GPL-3.0' } },
      foo: { dir: 'foo@1.0.0', json: { license: 'MPL-2.0' } },
    })
    const r = checkLicenses(root)
    expect(r.ok).toBe(false)
    expect(r.problems).toEqual([
      { name: '@scope/bar', version: '2.1.0', license: 'GPL-3.0', category: 'forbidden' },
      { name: 'foo', version: '1.0.0', license: 'MPL-2.0', category: 'conditional' },
      { name: 'peer-dep', version: '3.0.0', license: undefined, category: 'unknown' },
    ])
  })

  it('白名单中的未知或 MPL 包通过，禁止的包不能加白名单', () => {
    const root = fakeWorkspace(
      {
        '@scope/bar': { dir: '@scope+bar@2.1.0', json: { license: 'GPL-3.0' } },
        foo: { dir: 'foo@1.0.0', json: { license: 'MPL-2.0' } },
        'peer-dep': { dir: 'peer-dep@3.0.0', json: { license: 'CC-BY-4.0' } },
      },
      {
        'foo@1.0.0': 'ADR-099 登记：不修改地使用',
        'peer-dep@3.0.0': '数据文件，已人工审核',
        '@scope/bar@2.1.0': '试图放行 GPL',
      },
    )
    const r = checkLicenses(root)
    expect(r.problems.map((p) => p.name)).toEqual(['@scope/bar'])
  })
})

const multiDocLock = `---
lockfileVersion: '9.0'

importers:

  .:
    configDependencies: {}
    packageManagerDependencies:
      pnpm:
        specifier: 12.28.0
        version: 12.28.0

packages:

  pnpm@12.28.0:
    resolution: {integrity: sha512-p}

snapshots:

  pnpm@12.28.0: {}

---
${lock}
  bin-darwin@1.0.0:
    optional: true
`.replace(
  "packages:\n\n  '@scope/bar@2.1.0'",
  "packages:\n\n  bin-darwin@1.0.0:\n    resolution: {integrity: sha512-d}\n    os: [darwin]\n\n  '@scope/bar@2.1.0'",
)

describe('pnpm 12 多文档锁文件', () => {
  it('跳过 packageManager 文档，列出项目依赖', () => {
    expect(parseLockPackages(multiDocLock).map((p) => p.name)).toEqual(['bin-darwin', '@scope/bar', 'foo', 'peer-dep'])
  })

  it('标记可选依赖', () => {
    const pkgs = parseLockPackages(multiDocLock)
    expect(pkgs.find((p) => p.name === 'bin-darwin')?.optional).toBe(true)
    expect(pkgs.find((p) => p.name === 'foo')?.optional).toBeUndefined()
  })

  it('本平台未安装的可选依赖跳过并计数', () => {
    const root = mkdtempSync(join(tmpdir(), 'lic-'))
    writeFileSync(join(root, 'pnpm-lock.yaml'), multiDocLock)
    for (const [name, dir] of [
      ['@scope/bar', '@scope+bar@2.1.0'],
      ['foo', 'foo@1.0.0'],
      ['peer-dep', 'peer-dep@3.0.0'],
    ] as const) {
      const d = join(root, 'node_modules', '.pnpm', dir, 'node_modules', name)
      mkdirSync(d, { recursive: true })
      writeFileSync(join(d, 'package.json'), JSON.stringify({ license: 'MIT' }))
    }
    const r = checkLicenses(root)
    expect(r.problems).toEqual([])
    expect(r.skipped).toEqual(['bin-darwin@1.0.0'])
    expect(r.ok).toBe(true)
  })
})
