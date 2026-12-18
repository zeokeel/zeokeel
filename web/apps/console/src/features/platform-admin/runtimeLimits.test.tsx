import { describe, expect, it, vi } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { RuntimeLimitsView, UserRuntimeLimitsView } from './RuntimeLimitsCard.tsx'
import {
  clearUserRuntimeLimits,
  defaultsForm,
  defaultsInput,
  type LimitsForm,
  limitErrors,
  setRuntimeLimitDefaults,
  setUserRuntimeLimits,
  userLimitsInput,
} from './runtimeLimits.ts'

const capacity = { cpuMillis: 4000, memoryMB: 8192 }
const defaults = { cpuMillis: 1000, memoryMB: 1024, workspaceMB: 2048, sessionScratchMB: 2048, capacity }

describe('运行环境 → 资源限额（ADR-462）', () => {
  it('界面单位：CPU 按核、空间与内存按 GB；保存时换回毫核与 MB', () => {
    const f = defaultsForm(defaults)
    expect(f).toEqual({ cpu: 1, memory: 1, workspace: 2, scratch: 2 })
    expect(defaultsInput({ cpu: 1.5, memory: 2.5, workspace: 10, scratch: 0.25 })).toEqual({
      cpuMillis: 1500,
      memoryMB: 2560,
      workspaceMB: 10240,
      sessionScratchMB: 256,
    })
  })

  it('范围校验：CPU、内存不超过本机可用；空间按规格范围', () => {
    const ok: LimitsForm = { cpu: 4, memory: 8, workspace: 1024, scratch: 64 }
    expect(limitErrors(ok, capacity)).toEqual([])
    expect(limitErrors({ cpu: 4.25, memory: 8.5, workspace: 1025, scratch: 65 }, capacity)).toEqual([
      'cpu',
      'memory',
      'workspace',
      'scratch',
    ])
    expect(limitErrors({ cpu: 0.2, memory: 0.2, workspace: 0.2, scratch: 0.2 }, capacity)).toEqual([
      'cpu',
      'memory',
      'workspace',
      'scratch',
    ])
    expect(limitErrors({ cpu: null, memory: 1, workspace: 2, scratch: 2 }, capacity)).toEqual(['cpu'])
  })

  it('员工单独设置：沿用默认的项提交 null，其余换算单位', () => {
    expect(userLimitsInput('u1', { cpu: 2, memory: null, workspace: 20 })).toEqual({
      userId: 'u1',
      cpuMillis: 2000,
      memoryMB: null,
      workspaceMB: 20480,
    })
  })

  it('调用的能力与参数', async () => {
    const call = vi.fn().mockResolvedValue({})
    await setRuntimeLimitDefaults({ call }, { cpu: 1, memory: 1, workspace: 2, scratch: 2 }, { idempotencyKey: 'k' })
    expect(call).toHaveBeenCalledWith(
      'platform.runtime.limits.default.set',
      { cpuMillis: 1000, memoryMB: 1024, workspaceMB: 2048, sessionScratchMB: 2048 },
      { idempotencyKey: 'k' },
    )
    await setUserRuntimeLimits({ call }, 'u1', { cpu: null, memory: 2, workspace: null })
    expect(call).toHaveBeenLastCalledWith(
      'platform.runtime.limits.user.set',
      { userId: 'u1', cpuMillis: null, memoryMB: 2048, workspaceMB: null },
      {},
    )
    await clearUserRuntimeLimits({ call }, 'u1')
    expect(call).toHaveBeenLastCalledWith('platform.runtime.limits.user.clear', { userId: 'u1' }, {})
  })

  it('默认限额卡片：四项输入、本机可用上限、生效说明；不出现技术字段名', async () => {
    const html = await renderHtml(
      <RuntimeLimitsView
        form={defaultsForm(defaults)}
        capacity={capacity}
        errors={[]}
        dirty={false}
        busy={false}
        onChange={() => {}}
        onSave={() => {}}
      />,
    )
    expect(html).toContain('data-zk="runtime-limits"')
    for (const f of ['cpu', 'memory', 'workspace', 'scratch']) expect(html).toContain(`data-field="${f}"`)
    expect(html).toContain('本机最多 4 核')
    expect(html).toContain('本机最多 8 GB')
    expect(html).toContain('会话临时空间')
    expect(html).toContain('重置环境后清空')
    expect(html).toContain('data-action="runtime-limits-save"')
    expect(html).not.toMatch(/>[^<]*(cpuMillis|memoryMB|workspaceMB|sessionScratchMB)/)
  })

  it('员工限额：每项可沿用默认，显示生效值', async () => {
    const html = await renderHtml(
      <UserRuntimeLimitsView
        form={{ cpu: 2, memory: null, workspace: null }}
        effective={{ cpuMillis: 2000, memoryMB: 1024, workspaceMB: 2048 }}
        capacity={capacity}
        errors={[]}
        dirty
        busy={false}
        onChange={() => {}}
        onSave={() => {}}
        onClear={() => {}}
      />,
    )
    expect(html).toContain('data-zk="user-runtime-limits"')
    expect(html).toContain('沿用默认')
    expect(html).toContain('当前生效：2 核')
    expect(html).toContain('当前生效：1 GB')
    expect(html).toContain('当前生效：2 GB')
    expect(html).toContain('data-action="user-runtime-limits-save"')
    expect(html).toContain('data-action="user-runtime-limits-clear"')
    expect(html).not.toContain('会话临时空间')
  })

  it('英文文案齐全', async () => {
    const html = await renderHtml(
      <RuntimeLimitsView
        form={defaultsForm(defaults)}
        capacity={capacity}
        errors={['cpu']}
        dirty
        busy={false}
        onChange={() => {}}
        onSave={() => {}}
      />,
      'en-US',
    )
    expect(html).toContain('Session scratch space')
    expect(html).toContain('Out of the allowed range')
    expect(html).not.toContain('runtimeLimits.')
  })
})
