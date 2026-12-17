// 第 17.3 节第 7 条（真实后端）：上传附件 → 无权用户无法下载（第 13.1.3–13.1.4 节）。
import { ObjectListPage, RecordDetailPage, selectRef } from '../../pages/index.ts'
import { expect, PASSWORDS, realTest as test } from '../../support/real.ts'

test('路径 7：上传附件 → 无权用户无法下载 @real', async ({ page, request, world, loginAs }) => {
  void world
  const stamp = Date.now().toString(36)
  const s1 = await loginAs('sales1', PASSWORDS.sales1)
  await s1.must('crm.customer.create', { name: `附件客户-${stamp}` })

  const opps = new ObjectListPage(page, 'crm', 'opportunity')
  await opps.goto()
  const form = await opps.create()
  await form.fill('商机名称', `附件商机-${stamp}`)
  await selectRef(form, '客户', `附件客户-${stamp}`)
  await form.upload('合同扫描件', {
    name: '合同.pdf',
    mimeType: 'application/pdf',
    buffer: Buffer.from('%PDF-1.4\n%e2e\n'),
  })
  await form.submit()
  await expect(new RecordDetailPage(page).title()).toHaveText(`附件商机-${stamp}`)
  const id = new URL(page.url()).pathname.split('/').pop()
  const rec = await s1.must('crm.opportunity.get', { id })
  const fileId = String(rec.contract_file)
  expect(fileId).toMatch(/^[0-9a-f-]{36}$/)

  // 上传者：取得下载令牌并下载
  const mine = await s1.must('crm.file.get', { fileId })
  const dl = await request.get(String(mine.downloadUrl), {
    headers: { Authorization: `Download ${mine.downloadToken}` },
  })
  expect(dl.status()).toBe(200)
  // 不带令牌：401
  expect((await request.get(String(mine.downloadUrl))).status()).toBe(401)

  // 无权用户：取不到下载令牌
  const s2 = await loginAs('sales2', PASSWORDS.sales2)
  const denied = await s2.call('crm.file.get', { fileId })
  expect([403, 404]).toContain(denied.status)
  expect(JSON.stringify(denied.body)).not.toContain('downloadToken')
  // 别人的下载令牌不能用于其他文件路径以外的用途；令牌绑定文件 ID（第 13.1.3 节）
  // 下载地址为 /files/{app}/{id}（第 13.1.3 节）：同一应用下换一个文件 ID
  const other = String(mine.downloadUrl).replace(/[^/]+$/, '00000000-0000-7000-8000-000000000000')
  expect(other).not.toBe(String(mine.downloadUrl))
  const wrong = await request.get(other, {
    headers: { Authorization: `Download ${mine.downloadToken}` },
  })
  expect(wrong.status()).toBe(401)
})
