import { describe, expect, it } from 'vitest'
import {
  attachmentsForSend,
  type ComposerAttachment,
  canSendWith,
  composerAttachmentsReducer as r,
} from './attachments.ts'

const a = (id: string, kind: 'image' | 'file' = 'file'): ComposerAttachment => ({
  id,
  name: `${id}.${kind === 'image' ? 'png' : 'pdf'}`,
  size: 10,
  kind,
  status: 'uploading',
})

describe('输入框附件状态（ADR-431）', () => {
  it('添加 → 上传完成带路径 / 失败 → 移除', () => {
    let s = r([], { type: 'add', item: a('1') })
    s = r(s, { type: 'add', item: a('2', 'image') })
    s = r(s, { type: 'uploaded', id: '1', path: 'uploads/1.pdf', name: '1.pdf' })
    s = r(s, { type: 'failed', id: '2' })
    expect(s.map((x) => [x.id, x.status, x.path])).toEqual([
      ['1', 'done', 'uploads/1.pdf'],
      ['2', 'failed', undefined],
    ])
    s = r(s, { type: 'remove', id: '2' })
    expect(s).toHaveLength(1)
    expect(r(s, { type: 'clear' })).toEqual([])
  })
  it('先插入占位卡、准备完成后再更新名称/大小/类型：顺序按用户选择，不按准备完成顺序', () => {
    let s = r([], { type: 'add', item: a('1') })
    s = r(s, { type: 'add', item: a('2') })
    s = r(s, {
      type: 'prepared',
      id: '2',
      name: '压缩后.png',
      size: 5,
      kind: 'image',
      previewUrl: 'data:image/png;base64,eA==',
    })
    s = r(s, { type: 'prepared', id: '1', name: '改名.pdf', size: 20, kind: 'file' })
    expect(s.map((x) => x.id)).toEqual(['1', '2'])
    expect(s[0]).toMatchObject({ name: '改名.pdf', size: 20, kind: 'file', status: 'uploading' })
    expect(s[1]).toMatchObject({
      name: '压缩后.png',
      size: 5,
      kind: 'image',
      status: 'uploading',
      previewUrl: 'data:image/png;base64,eA==',
    })
  })
  it('只发送上传完成的附件（path + 名称 + 类型）', () => {
    const s: ComposerAttachment[] = [
      { ...a('1'), status: 'done', path: 'uploads/1.pdf' },
      { ...a('2', 'image'), status: 'failed' },
    ]
    expect(attachmentsForSend(s)).toEqual([{ path: 'uploads/1.pdf', name: '1.pdf', size: 10, kind: 'file' }])
  })
  it('可以发送：有文字或有已上传附件；有上传中的附件时不能发送', () => {
    expect(canSendWith('', [])).toBe(false)
    expect(canSendWith('hi', [])).toBe(true)
    expect(canSendWith('', [{ ...a('1'), status: 'done', path: 'p' }])).toBe(true)
    expect(canSendWith('hi', [a('1')])).toBe(false)
    expect(canSendWith('', [{ ...a('1'), status: 'failed' }])).toBe(false)
  })
})
