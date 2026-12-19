import { describe, expect, it, vi } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { WorkspaceUploadMaxView } from './WorkspaceUploadMax.tsx'
import {
  getWorkspaceUploadMax,
  saveWorkspaceUploadMax,
  UPLOAD_MAX_DEFAULT_MB,
  UPLOAD_MAX_KEY,
  uploadMaxFrom,
  uploadMaxValid,
} from './workspaceUpload.ts'

describe('运行环境 → 单个文件上传上限 agent.workspace.upload_max（ADR-481）', () => {
  it('未设置或非法时取默认 1024 MB；范围 1–10240 的整数', () => {
    expect(UPLOAD_MAX_KEY).toBe('agent.workspace.upload_max')
    expect(uploadMaxFrom(undefined)).toBe(UPLOAD_MAX_DEFAULT_MB)
    expect(uploadMaxFrom({ [UPLOAD_MAX_KEY]: 2048 })).toBe(2048)
    expect(uploadMaxFrom({ [UPLOAD_MAX_KEY]: 0 })).toBe(1024)
    expect(uploadMaxFrom({ [UPLOAD_MAX_KEY]: 'x' })).toBe(1024)
    expect(uploadMaxValid(1)).toBe(true)
    expect(uploadMaxValid(10240)).toBe(true)
    expect(uploadMaxValid(10241)).toBe(false)
    expect(uploadMaxValid(1.5)).toBe(false)
    expect(uploadMaxValid(Number.NaN)).toBe(false)
  })

  it('读写经 platform.settings.get / update', async () => {
    const call = vi.fn(async () => ({ settings: {} }))
    await getWorkspaceUploadMax({ call } as never)
    await saveWorkspaceUploadMax({ call } as never, 2048, { idempotencyKey: 'k' })
    expect(call).toHaveBeenNthCalledWith(1, 'platform.settings.get', { keys: [UPLOAD_MAX_KEY] }, {})
    expect(call).toHaveBeenNthCalledWith(
      2,
      'platform.settings.update',
      { values: { [UPLOAD_MAX_KEY]: 2048 } },
      { idempotencyKey: 'k' },
    )
  })

  it('界面：输入框带设置键；非法值时提示且保存不可用', async () => {
    const ok = await renderHtml(
      <WorkspaceUploadMaxView value={1024} dirty busy={false} onChange={() => {}} onSave={() => {}} />,
    )
    expect(ok).toContain('data-field="agent.workspace.upload_max"')
    expect(ok).toContain('data-action="workspace-upload-max-save"')
    const bad = await renderHtml(
      <WorkspaceUploadMaxView value={0} dirty busy={false} onChange={() => {}} onSave={() => {}} />,
    )
    expect(bad).toMatch(
      /data-action="workspace-upload-max-save"[^>]*disabled|disabled[^>]*data-action="workspace-upload-max-save"/,
    )
  })
})
