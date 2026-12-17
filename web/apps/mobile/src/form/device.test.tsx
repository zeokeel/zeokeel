import { createAjv } from '@zeokeel/jsonforms-antd'
import type { ObjectSchema } from '@zeokeel/renderer'
import { describe, expect, it } from 'vitest'
import { renderHtml } from '../testing.tsx'
import { DeviceProvider } from './device.tsx'
import { MobileForm } from './MobileForm.tsx'

const schema: ObjectSchema = {
  type: 'object',
  properties: {
    code: { type: 'string', title: '编号', 'x-zeokeel-ui': { widget: 'scan' } },
    asset: {
      type: 'string',
      format: 'uuid',
      title: '资产',
      'x-zeokeel-type': 'ref',
      'x-zeokeel-ref': { object: 'asset' },
      'x-zeokeel-ui': { widget: 'scan' },
    },
    where: { type: 'object', title: '签到位置', 'x-zeokeel-type': 'json', 'x-zeokeel-ui': { widget: 'location' } },
    photos: {
      type: 'array',
      title: '现场照片',
      'x-zeokeel-type': 'multifile',
      items: { type: 'string', format: 'uuid' },
      'x-zeokeel-ui': { widget: 'camera', watermark: ['time', 'user'] },
    },
  },
}
const ui = {
  type: 'VerticalLayout',
  elements: ['code', 'asset', 'where', 'photos'].map((f) => ({ type: 'Control', scope: `#/properties/${f}` })),
}
const ajv = createAjv()

describe('移动端设备控件（ADR-098）', () => {
  it('扫码：文本字段为输入框 + 扫码按钮；关联字段为选择器 + 扫码按钮', async () => {
    const html = await renderHtml(
      <MobileForm schema={schema} uischema={ui} data={{ code: 'AS-1' }} ajv={ajv} object="visit" onChange={() => {}} />,
    )
    expect(html.match(/data-widget="scan"/g)?.length).toBe(2)
    expect(html.match(/data-action="scan"/g)?.length).toBe(2)
    expect(html).toContain('value="AS-1"')
    expect(html).toContain('m-trigger')
  })
  it('定位：显示坐标、精度与地图外链', async () => {
    const html = await renderHtml(
      <MobileForm
        schema={schema}
        uischema={ui}
        data={{ where: { lat: 31.2304, lng: 121.4737, accuracy: 8, at: '2026-12-12T01:00:00Z', source: 'gps' } }}
        ajv={ajv}
        object="visit"
        onChange={() => {}}
      />,
    )
    expect(html).toContain('31.23040, 121.47370 ±8m')
    expect(html).toContain('在地图中打开')
    expect(html).toContain('重新定位')
  })
  it('拍照：后置摄像头、只接受图片；本机暂存的照片带标记', async () => {
    const html = await renderHtml(
      <DeviceProvider value={{ isLocal: (id) => id === 'local-1' }}>
        <MobileForm
          schema={schema}
          uischema={ui}
          data={{ photos: ['local-1'] }}
          labels={{ photos: [{ value: 'local-1', label: '现场.jpg' }] }}
          ajv={ajv}
          object="visit"
          onChange={() => {}}
        />
      </DeviceProvider>,
    )
    expect(html).toContain('accept="image/*"')
    expect(html).toContain('capture="environment"')
    expect(html).toContain('data-local="true"')
    expect(html).toContain('拍照')
  })
  it('只读时定位不显示按钮', async () => {
    const ro: ObjectSchema = {
      ...schema,
      properties: { ...schema.properties, where: { ...schema.properties?.where, readOnly: true } },
    }
    const html = await renderHtml(
      <MobileForm schema={ro} uischema={ui} data={{}} ajv={ajv} object="visit" onChange={() => {}} />,
    )
    expect(html).toContain('尚未定位')
    expect(html).not.toContain('data-action="locate"')
  })
})
