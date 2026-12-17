// 第 17.3 节第 7 条：上传附件 → 无权用户无法下载（第 13.1.3–13.1.4 节）。
import { PASSWORD } from '../../mock/crm.ts'
import { callInPage, ObjectListPage, RecordDetailPage, Shell } from '../../pages/index.ts'
import { expect, mockTest as test } from '../../support/fixtures.ts'

const PDF = { name: '合同.pdf', mimeType: 'application/pdf', buffer: Buffer.from('%PDF-1.4\n%e2e\n') }

test('路径 7：上传附件 → 无权用户无法下载 @mock', async ({ page, backend, crm, loginAs }) => {
  await loginAs('sales1')
  const opps = new ObjectListPage(page, 'crm', 'opportunity')
  await opps.goto()
  const form = await opps.create()
  await form.fill('商机名称', '带合同的商机')
  await form.upload('合同扫描件', PDF)
  await form.submit()
  await expect(new RecordDetailPage(page).title()).toHaveText('带合同的商机')

  // 两步上传：file.upload 取得令牌 → PUT /files/<id>（Authorization: Upload <token>）
  const up = backend.callsOf('crm.file.upload')[0]
  expect(up?.args).toMatchObject({
    object: 'opportunity',
    field: 'contract_file',
    name: '合同.pdf',
    mime: 'application/pdf',
  })
  const rec = crm.findByName('opportunity', '带合同的商机')
  const fileId = String(rec.contract_file)
  expect(backend.uploads.get(fileId)?.bytes).toBe(PDF.buffer.length)

  // 上传者可以取得下载令牌
  const mine = await callInPage(page, 'crm.file.get', { fileId })
  expect(mine.status).toBe(200)
  expect(mine.body).toMatchObject({ name: '合同.pdf', downloadUrl: `/files/${fileId}` })
  // 没有下载令牌直接访问文件：401
  const direct = await page.evaluate(async (u) => (await fetch(u)).status, `/files/${fileId}`)
  expect(direct).toBe(401)

  // 无权用户（看不到该商机的 sales2）：取不到下载令牌
  const shell = new Shell(page)
  await shell.switchUser('sales2', PASSWORD)
  const denied = await callInPage(page, 'crm.file.get', { fileId })
  expect([403, 404]).toContain(denied.status)
  expect(JSON.stringify(denied.body)).not.toContain('downloadToken')

  // 上级经理能读到引用该文件的记录，因此可以下载
  await shell.switchUser('manager1', PASSWORD)
  const mgr = await callInPage(page, 'crm.file.get', { fileId })
  expect(mgr.status).toBe(200)
})
