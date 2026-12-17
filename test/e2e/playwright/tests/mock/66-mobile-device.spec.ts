// 移动端设备能力（ADR-098，第 12.6 节）：定位（模拟 geolocation，误差超出要求时提示重新定位）、拍照（压缩为 JPEG 后上传，
// 原图不上传）、扫码（浏览器不支持 BarcodeDetector 时提示手工输入；支持时按业务编号匹配关联记录）、
// 离线新建（离线提交进入本机队列，恢复联网后自动提交；校验失败的留在 "待提交" 中修改）、表单草稿恢复。
import { type Args, invalid, type MockBackend, newId } from '../../mock/backend.ts'
import type { CrmScenario } from '../../mock/crm.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

type Manifest = { etag: string; objects: Record<string, unknown>; objectIds: Record<string, string> } & Record<
  string,
  unknown
>

const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  'base64',
)

const objects = {
  asset: {
    id: 'obj_asset',
    title: '资产',
    titleField: 'name',
    history: false,
    schema: {
      type: 'object',
      required: ['name'],
      properties: {
        name: { type: 'string', title: '资产名称' },
        code: { type: 'string', title: '资产编号', 'x-zeokeel-type': 'autonumber', readOnly: true },
      },
    },
  },
  site_visit: {
    id: 'obj_site_visit',
    title: '巡检记录',
    titleField: 'title',
    history: false,
    schema: {
      type: 'object',
      required: ['title'],
      properties: {
        title: { type: 'string', title: '巡检事项' },
        tag: { type: 'string', title: '标签号', 'x-zeokeel-ui': { widget: 'scan' } },
        asset: {
          type: 'string',
          format: 'uuid',
          title: '巡检资产',
          'x-zeokeel-type': 'ref',
          'x-zeokeel-ref': { object: 'asset' },
          'x-zeokeel-ui': { widget: 'scan' },
        },
        checkin: {
          type: 'object',
          title: '签到位置',
          'x-zeokeel-type': 'json',
          'x-zeokeel-ui': { widget: 'location', location: { maxAccuracy: 100 } },
        },
        photos: {
          type: 'array',
          title: '现场照片',
          'x-zeokeel-type': 'multifile',
          items: { type: 'string', format: 'uuid' },
          'x-zeokeel-ui': { widget: 'camera', watermark: ['time', 'user'] },
        },
      },
    },
  },
}

type Rec = Record<string, unknown> & { id: string; row_version: number }

function install(backend: MockBackend, crm: CrmScenario, opts: { rejectFirst?: boolean } = {}) {
  const visits = new Map<string, Rec>()
  const asset: Rec = { id: newId(), row_version: 1, name: '一号配电柜', code: 'AS-0001' }
  backend.on('crm.ui.manifest', (_a, ctx) => {
    const m = crm.manifest(ctx.user) as Manifest
    m.objects = { ...m.objects, ...structuredClone(objects) }
    for (const [name, o] of Object.entries(objects)) m.objectIds[o.id] = name
    return { ...m, etag: `${m.etag}-m5d` }
  })
  backend.on('crm.asset.query', (a) => {
    const f = a.filter as { field?: string; op?: string; value?: unknown } | undefined
    const hit =
      !f ||
      (f.op === 'eq' && asset[f.field ?? ''] === f.value) ||
      (f.op === 'in' && Array.isArray(f.value) && f.value.includes(asset.id)) ||
      (f.op === 'contains' && String(asset.name).includes(String(f.value)))
    return { items: hit ? [asset] : [], hasMore: false, nextCursor: null }
  })
  backend.on('crm.asset.get', () => asset)
  // "我的" 页需要所属部门（与真实后端的输出一致）
  backend.on('platform.user.me', (_a, ctx) => ({
    id: ctx.user.id,
    username: ctx.user.username,
    displayName: ctx.user.displayName,
    departments: [],
    platformRoles: ctx.user.role === 'admin' ? ['platform_admin'] : [],
  }))
  backend.on('crm.site_visit.query', () => ({ items: [...visits.values()], hasMore: false, nextCursor: null }))
  backend.on('crm.site_visit.get', (a) => visits.get(String(a.id)))
  let rejected = false
  backend.on('crm.site_visit.create', {
    title: '新建巡检记录',
    risk: 'low',
    handler: (a: Args) => {
      if (opts.rejectFirst && !rejected) {
        rejected = true
        throw invalid('巡检事项不能少于 2 个字', [
          { field: 'title', reason: 'FieldValueInvalid', message: '巡检事项不能少于 2 个字' },
        ])
      }
      const { idempotency_key: _k, ...rest } = a
      const r: Rec = { ...rest, id: newId(), row_version: 1 }
      visits.set(r.id, r)
      return r
    },
  })
  backend.on('crm.file.upload', (a) => {
    const id = newId()
    return { fileId: id, uploadUrl: `/files/${id}`, uploadToken: `upload-${id}`, expiresAt: '2099-01-01T00:00:00Z', ...a }
  })
  return { visits, asset }
}

const toast = (page: import('@playwright/test').Page) => page.locator('.adm-toast-main')

test.beforeEach(async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 })
})

test('定位：允许定位后显示坐标、精度与地图外链；误差超过要求时提示重新定位 @mock', async ({
  page,
  context,
  backend,
  crm,
  loginAs,
  baseURL,
}) => {
  install(backend, crm)
  await loginAs('admin')
  await context.grantPermissions(['geolocation'], { origin: baseURL ?? '' })
  await context.setGeolocation({ latitude: 31.2304, longitude: 121.4737, accuracy: 500 })
  await page.goto('/m/a/crm/objects/site_visit/new')
  const field = page.locator('[data-field="checkin"]')
  await expect(field).toContainText('尚未定位')
  await field.locator('[data-action="locate"]').click()
  await expect(toast(page)).toContainText('超过要求的 100 米')
  await expect(field).toContainText('尚未定位')

  await context.setGeolocation({ latitude: 31.2304, longitude: 121.4737, accuracy: 20 })
  await field.locator('[data-action="locate"]').click()
  await expect(field).toContainText('31.23040, 121.47370 ±20m')
  await expect(field.getByRole('link', { name: '在地图中打开' })).toHaveAttribute(
    'href',
    /openstreetmap\.org\/\?mlat=31\.2304&mlon=121\.4737/,
  )

  await page.locator('[data-field="title"] input').fill('配电房例行巡检')
  await page.locator('[data-action="submit"]').click()
  await expect.poll(() => backend.callsOf('crm.site_visit.create').length).toBe(1)
  expect(backend.callsOf('crm.site_visit.create')[0]?.args.checkin).toMatchObject({
    lat: 31.2304,
    lng: 121.4737,
    accuracy: 20,
    source: 'gps',
  })
})

test('拍照：照片在浏览器中压缩为 JPEG 后上传到附件字段（原图不上传） @mock', async ({ page, backend, crm, loginAs }) => {
  install(backend, crm)
  await loginAs('admin')
  await page.goto('/m/a/crm/objects/site_visit/new')
  const field = page.locator('[data-field="photos"]')
  const input = field.locator('input[type="file"]')
  await expect(input).toHaveAttribute('accept', 'image/*')
  await expect(input).toHaveAttribute('capture', 'environment')
  await input.setInputFiles({ name: '现场.png', mimeType: 'image/png', buffer: PNG })
  await expect(field).toContainText('现场.jpg')
  const up = backend.callsOf('crm.file.upload')[0]
  expect(up?.args).toMatchObject({ object: 'site_visit', field: 'photos', name: '现场.jpg', mime: 'image/jpeg' })
  expect([...backend.uploads.values()][0]?.type).toBe('image/jpeg')
})

test('扫码：浏览器不支持（如 iOS）时提示手工输入 @mock', async ({
  page,
  backend,
  crm,
  loginAs,
}) => {
  install(backend, crm)
  await loginAs('admin')
  // 不支持 BarcodeDetector（如 iOS Safari）
  await page.addInitScript(() => {
    delete (globalThis as { BarcodeDetector?: unknown }).BarcodeDetector
  })
  await page.goto('/m/a/crm/objects/site_visit/new')
  const tag = page.locator('[data-field="tag"]')
  await tag.locator('[data-action="scan"]').click()
  await expect(toast(page)).toContainText('当前浏览器不支持扫码，请手工输入')
  await tag.locator('input').fill('TAG-9')
  await expect(tag.locator('input')).toHaveValue('TAG-9')
})

test('扫码：摄像头不可用时拍照识别，按业务编号匹配关联记录 @mock', async ({ page, backend, crm, loginAs }) => {
  install(backend, crm)
  await loginAs('admin')
  await page.addInitScript(() => {
    class FakeDetector {
      static async getSupportedFormats() {
        return ['qr_code', 'code_128']
      }
      async detect() {
        return [{ rawValue: 'AS-0001' }]
      }
    }
    ;(globalThis as { BarcodeDetector?: unknown }).BarcodeDetector = FakeDetector
    Object.defineProperty(navigator, 'mediaDevices', {
      value: { getUserMedia: () => Promise.reject(new DOMException('denied', 'NotAllowedError')) },
    })
  })
  await page.goto('/m/a/crm/objects/site_visit/new')
  const asset = page.locator('[data-field="asset"]')
  await asset.locator('[data-action="scan"]').click()
  const scanner = page.locator('[data-role="scanner"]')
  await expect(scanner).toContainText('无法打开摄像头')
  await scanner.locator('input[type="file"]').setInputFiles({ name: 'code.png', mimeType: 'image/png', buffer: PNG })
  await expect(asset).toContainText('一号配电柜')
  expect(backend.callsOf('crm.asset.query').some((c) => (c.args.filter as { field?: string })?.field === 'code')).toBe(
    true,
  )
})

test('离线新建：离线时提交进入本机队列，恢复联网后自动提交并提示 @mock', async ({
  page,
  context,
  backend,
  crm,
  loginAs,
}) => {
  const s = install(backend, crm)
  await loginAs('admin')
  await page.goto('/m/a/crm/objects/site_visit/new')
  await page.locator('[data-field="title"] input').fill('夜间巡检')
  await context.setOffline(true)
  await expect(page.locator('[data-role="offline-banner"]')).toBeVisible()
  await page.locator('[data-action="submit"]').click()
  await expect(toast(page)).toContainText('已保存在本机')
  expect(backend.callsOf('crm.site_visit.create')).toHaveLength(0)

  await context.setOffline(false)
  await expect(toast(page)).toContainText('1 条离线记录已提交')
  const calls = backend.callsOf('crm.site_visit.create')
  expect(calls).toHaveLength(1)
  expect(calls[0]?.args).toMatchObject({ title: '夜间巡检' })
  expect(String(calls[0]?.args.idempotency_key)).toMatch(/^[0-9a-f-]{36}$/)
  expect([...s.visits.values()].map((v) => v.title)).toEqual(['夜间巡检'])
})

test('离线新建：联网后校验失败的留在"待提交"中，修改后提交 @mock', async ({
  page,
  context,
  backend,
  crm,
  loginAs,
}) => {
  const s = install(backend, crm, { rejectFirst: true })
  await loginAs('admin')
  await page.goto('/m/a/crm/objects/site_visit/new')
  await page.locator('[data-field="title"] input').fill('巡')
  await context.setOffline(true)
  await page.locator('[data-action="submit"]').click()
  await expect(toast(page)).toContainText('已保存在本机')
  await context.setOffline(false)
  await expect(toast(page)).toContainText('没有提交成功')

  await page.goto('/m/me')
  await page.locator('[data-role="pending-entry"]').click()
  const list = page.locator('[data-role="pending-list"]')
  await expect(list).toContainText('巡检记录 · 巡')
  await expect(list).toContainText('巡检事项不能少于 2 个字')
  await list.locator('[data-action="pending-edit"]').click()
  await expect(page.locator('[data-role="queued-error"]')).toContainText('巡检事项不能少于 2 个字')
  const title = page.locator('[data-field="title"] input')
  await expect(title).toHaveValue('巡')
  await title.fill('巡检二号楼')
  await page.locator('[data-action="submit"]').click()
  await expect.poll(() => [...s.visits.values()].map((v) => v.title)).toEqual(['巡检二号楼'])
  await page.goto('/m/me')
  await expect(page.locator('[data-role="pending-entry"]')).toHaveCount(0)
})

test('表单草稿：未提交的内容自动保存，重新打开时可恢复 @mock', async ({ page, backend, crm, loginAs }) => {
  install(backend, crm)
  await loginAs('admin')
  await page.goto('/m/a/crm/objects/site_visit/new')
  await page.locator('[data-field="title"] input').fill('草稿中的巡检')
  // 防抖 2 秒后保存到本机
  await page.waitForTimeout(2600)
  await page.reload()
  const notice = page.locator('[data-role="draft-restore"]')
  await expect(notice).toContainText('恢复上次未提交的内容')
  await notice.locator('[data-action="restore-draft"]').click()
  await expect(page.locator('[data-field="title"] input')).toHaveValue('草稿中的巡检')
  await expect(notice).toHaveCount(0)
})
