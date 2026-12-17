import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { RuntimeMirrorsView } from './RuntimeMirrorsCard.tsx'
import {
  MIRROR_DEFAULTS,
  MIRROR_KEYS,
  mirrorProblem,
  mirrorsErrors,
  mirrorsFrom,
  mirrorsSaveValues,
} from './runtimeMirrors.ts'

describe('运行环境 → 软件源（ADR-418）', () => {
  it('设置键与默认国内源与后端一致（runtime_mirrors.go）', () => {
    expect(MIRROR_KEYS).toEqual({ npm: 'runtime.mirror.npm_registry', pypi: 'runtime.mirror.pypi_index' })
    expect(MIRROR_DEFAULTS).toEqual({
      npm: 'https://registry.npmmirror.com',
      pypi: 'https://mirrors.aliyun.com/pypi/simple/',
    })
  })

  it('未设置取默认；已设置取设置值；非法值回退默认', () => {
    expect(mirrorsFrom(undefined)).toEqual({ ...MIRROR_DEFAULTS })
    expect(
      mirrorsFrom({ 'runtime.mirror.npm_registry': 'https://nexus.corp/npm/', 'runtime.mirror.pypi_index': 'ftp://x' }),
    ).toEqual({ npm: 'https://nexus.corp/npm/', pypi: MIRROR_DEFAULTS.pypi })
  })

  it('地址校验：http/https 完整地址，不含空白与引号', () => {
    expect(mirrorProblem('https://registry.npmmirror.com')).toBe(false)
    expect(mirrorProblem('http://nexus.corp.local:8081/repository/pypi/simple/')).toBe(false)
    for (const bad of [
      '',
      '  ',
      'registry.npmmirror.com',
      'ftp://a.com/',
      'https://',
      'https://a b.com',
      'https://a.com/"',
    ]) {
      expect(mirrorProblem(bad)).toBe(true)
    }
    expect(mirrorsErrors({ npm: 'https://ok.com', pypi: 'bad' })).toEqual(['pypi'])
  })

  it('保存时去掉首尾空白、按设置键提交', () => {
    expect(mirrorsSaveValues({ npm: ' https://a.com/ ', pypi: 'https://b.com/simple/' })).toEqual({
      'runtime.mirror.npm_registry': 'https://a.com/',
      'runtime.mirror.pypi_index': 'https://b.com/simple/',
    })
  })

  it('显示当前使用的源，区分默认与自定义；业务化说明，不出现设置键与环境变量名', async () => {
    const html = await renderHtml(
      <RuntimeMirrorsView
        saved={{ npm: 'https://nexus.corp/npm/', pypi: MIRROR_DEFAULTS.pypi }}
        form={{ npm: 'https://nexus.corp/npm/', pypi: MIRROR_DEFAULTS.pypi }}
        errors={[]}
        dirty={false}
        busy={false}
        onChange={() => {}}
        onReset={() => {}}
        onSave={() => {}}
      />,
    )
    expect(html).toContain('data-zk="runtime-mirrors"')
    expect(html).toContain('https://nexus.corp/npm/')
    expect(html).toContain('已自定义')
    expect(html).toContain('默认国内源')
    expect(html).toContain('下一条命令起生效')
    expect(html).toContain('data-action="runtime-mirrors-save"')
    expect(html).toContain('data-action="runtime-mirrors-reset"')
    expect(html).not.toMatch(/>[^<]*runtime\.mirror\./)
    expect(html).not.toMatch(/>[^<]*(NPM_CONFIG_REGISTRY|PIP_INDEX_URL|UV_DEFAULT_INDEX)/)
  })

  it('非法地址显示错误提示并禁用保存', async () => {
    const html = await renderHtml(
      <RuntimeMirrorsView
        saved={{ ...MIRROR_DEFAULTS }}
        form={{ npm: 'registry', pypi: MIRROR_DEFAULTS.pypi }}
        errors={['npm']}
        dirty
        busy={false}
        onChange={() => {}}
        onReset={() => {}}
        onSave={() => {}}
      />,
    )
    expect(html).toContain('请填写 http:// 或 https:// 开头的完整地址')
    expect(html).toMatch(
      /data-action="runtime-mirrors-save"[^>]*disabled|disabled[^>]*data-action="runtime-mirrors-save"/,
    )
  })

  it('英文文案齐全', async () => {
    const html = await renderHtml(
      <RuntimeMirrorsView
        saved={{ ...MIRROR_DEFAULTS }}
        form={{ ...MIRROR_DEFAULTS }}
        errors={[]}
        dirty={false}
        busy={false}
        onChange={() => {}}
        onReset={() => {}}
        onSave={() => {}}
      />,
      'en-US',
    )
    expect(html).toContain('Node.js package source')
    expect(html).not.toContain('runtimeMirrors.')
  })
})
