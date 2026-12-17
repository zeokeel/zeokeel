import { createI18n, I18nextProvider } from '@zeokeel/i18n'
import type { ReactNode } from 'react'
import { renderToString } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { EntitySelect } from './EntitySelect.tsx'
import { FileUpload } from './FileUpload.tsx'
import { RichTextEditor } from './RichTextEditor.tsx'
import { type PickerSource, PickerSourceProvider } from './source.tsx'

const source: PickerSource = {
  search: async () => [],
  resolve: async () => [],
  upload: async () => ({ id: 'f1', name: 'a.pdf' }),
}

async function render(node: ReactNode): Promise<string> {
  const i18n = await createI18n('zh-CN')
  return renderToString(
    <I18nextProvider i18n={i18n}>
      <PickerSourceProvider source={source}>{node}</PickerSourceProvider>
    </I18nextProvider>,
  )
}

describe('EntitySelect（人员、部门、记录选择）', () => {
  it('已选值显示 initialOptions 中的标签', async () => {
    const html = await render(
      <EntitySelect
        kind="record"
        target={{ object: 'x' }}
        value="r1"
        initialOptions={[{ value: 'r1', label: '甲公司' }]}
      />,
    )
    expect(html).toContain('甲公司')
  })

  it('多选显示全部已选标签', async () => {
    const html = await render(
      <EntitySelect
        kind="user"
        multiple
        value={['u1', 'u2']}
        initialOptions={[
          { value: 'u1', label: '张三' },
          { value: 'u2', label: '李四' },
        ]}
      />,
    )
    expect(html).toContain('张三')
    expect(html).toContain('李四')
  })

  it('禁用状态与可访问名称', async () => {
    const html = await render(<EntitySelect kind="department" value={undefined} disabled aria-label="所属部门" />)
    expect(html).toContain('ant-select-disabled')
    expect(html).toContain('aria-label="所属部门"')
  })
})

describe('FileUpload', () => {
  it('显示已有文件名', async () => {
    const html = await render(
      <FileUpload
        target={{ object: 'x', field: 'f' }}
        value="f1"
        initialOptions={[{ value: 'f1', label: '合同.pdf' }]}
      />,
    )
    expect(html).toContain('合同.pdf')
  })

  it('只读时不显示上传按钮', async () => {
    const html = await render(<FileUpload target={{ object: 'x', field: 'f' }} value={undefined} disabled />)
    expect(html).not.toContain('data-action="upload"')
    const html2 = await render(<FileUpload target={{ object: 'x', field: 'f' }} value={undefined} />)
    expect(html2).toContain('data-action="upload"')
  })
})

describe('RichTextEditor', () => {
  it('载入内容前清洗 HTML', async () => {
    const html = await render(<RichTextEditor value={'<p>a</p><img src=x onerror="alert(1)">'} />)
    expect(html).toContain('<p>a</p>')
    expect(html).not.toContain('onerror')
  })

  it('工具栏按钮有可访问名称；禁用时不可编辑且无工具栏', async () => {
    const html = await render(<RichTextEditor value="" aria-label="说明" />)
    expect(html).toContain('aria-label="粗体"')
    expect(html).toContain('contentEditable="true"')
    expect(html).toContain('aria-label="说明"')
    const ro = await render(<RichTextEditor value="" disabled />)
    expect(ro).toContain('contentEditable="false"')
    expect(ro).not.toContain('aria-label="粗体"')
  })
})
