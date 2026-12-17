import { describe, expect, it } from 'vitest'
import { renderForm } from '../testing.tsx'
import type { FieldSchema } from '../widgets.ts'
import { widgetOf } from '../widgets.ts'

const one = (s: FieldSchema, data: unknown = undefined) =>
  renderForm({
    schema: { type: 'object', properties: { f: { title: '字段', ...s } } },
    uischema: { type: 'Control', scope: '#/properties/f' },
    data: data === undefined ? {} : { f: data },
  })

describe('设备控件的选择（ADR-098）', () => {
  it.each<[string | undefined, FieldSchema]>([
    ['scan', { type: 'string', 'x-zeokeel-ui': { widget: 'scan' } }],
    // ref 字段的扫码在桌面端退化为记录选择
    [
      'record',
      { type: 'string', format: 'uuid', 'x-zeokeel-ref': { object: 'asset' }, 'x-zeokeel-ui': { widget: 'scan' } },
    ],
    ['location', { type: 'object', 'x-zeokeel-type': 'json', 'x-zeokeel-ui': { widget: 'location' } }],
    ['camera', { type: 'string', format: 'uuid', 'x-zeokeel-type': 'file', 'x-zeokeel-ui': { widget: 'camera' } }],
    [
      'camera',
      { type: 'array', 'x-zeokeel-type': 'multifile', items: { type: 'string' }, 'x-zeokeel-ui': { widget: 'camera' } },
    ],
    // 与类型不匹配时取默认控件
    ['number', { type: 'integer', 'x-zeokeel-ui': { widget: 'scan' } }],
    ['input', { type: 'string', 'x-zeokeel-ui': { widget: 'camera' } }],
  ])('%s ← %j', (w, s) => {
    expect(widgetOf(s)).toBe(w)
  })
})

describe('桌面端设备控件', () => {
  it('scan：文本输入', async () => {
    const html = await one({ type: 'string', 'x-zeokeel-ui': { widget: 'scan' } }, 'AS-1')
    expect(html).toContain('data-widget="scan"')
    expect(html).toContain('value="AS-1"')
  })
  it('location：显示坐标、精度与地图外链；可重新定位', async () => {
    const html = await one(
      { type: 'object', 'x-zeokeel-type': 'json', 'x-zeokeel-ui': { widget: 'location' } },
      { lat: 31.2304, lng: 121.4737, accuracy: 12, at: '2026-12-12T01:00:00Z', source: 'gps' },
    )
    expect(html).toContain('data-widget="location"')
    expect(html).toContain('31.23040, 121.47370 ±12m')
    expect(html).toContain('https://www.openstreetmap.org/?mlat=31.2304&amp;mlon=121.4737')
    expect(html).toContain('target="_blank"')
    expect(html).toContain('data-action="locate"')
  })
  it('location：无值时显示获取位置', async () => {
    const html = await one({ type: 'object', 'x-zeokeel-type': 'json', 'x-zeokeel-ui': { widget: 'location' } })
    expect(html).toContain('获取当前位置')
  })
  it('camera：只接受图片', async () => {
    const html = await one({
      type: 'string',
      format: 'uuid',
      'x-zeokeel-type': 'file',
      'x-zeokeel-ui': { widget: 'camera' },
    })
    expect(html).toContain('data-widget="camera"')
    expect(html).toContain('accept="image/*"')
  })
})
