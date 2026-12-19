import { describe, expect, it } from 'vitest'
import { renderHtml } from '../../shared/testing.tsx'
import { PermissionMatrixView } from './PermissionMatrix.tsx'
import { permissionMatrix } from './permissions.ts'

const SRC = `apiVersion: zeokeel.com/v1
kind: Object
metadata:
  name: customer
  title: 客户
---
apiVersion: zeokeel.com/v1
kind: Object
metadata:
  name: contract
  title: 合同
---
apiVersion: zeokeel.com/v1
kind: Role
metadata:
  name: sales
  title: 销售
spec:
  permissions:
    - objects: [contract]
      actions: [read, update]
      rows:
        - scope: owner
      fields:
        readOnly: [name]
`

describe('PermissionMatrixView', () => {
  it('按显示名列出对象与动作，数据范围与字段限制用业务语言', async () => {
    const html = await renderHtml(
      <PermissionMatrixView matrix={permissionMatrix(SRC)} selected="sales" onToggle={() => {}} onScope={() => {}} />,
    )
    for (const s of ['客户', '合同', '查看', '新建', '编辑', '删除', '数据范围', '本人负责的', '另有字段限制或条件'])
      expect(html).toContain(s)
    // 程序名只出现在属性中（供测试定位），不出现在可见文字中
    const text = html.replace(/<[^>]*>/g, ' ')
    expect(text).not.toContain('contract')
    expect(text).not.toContain('owner')
    // 合同：查看、编辑已勾选
    expect(html.match(/ant-checkbox-checked/g)?.length).toBe(2)
  })

  it('没有角色时提示新建', async () => {
    const html = await renderHtml(
      <PermissionMatrixView
        matrix={permissionMatrix(SRC.split('---\n').slice(0, 2).join('---\n'))}
        onToggle={() => {}}
        onScope={() => {}}
      />,
    )
    expect(html).toContain('还没有角色')
  })

  it('多个角色时角色切换放在列表工具栏（Toolbar）左侧（第 12.10.4 节，ADR-480）', async () => {
    const two = `${SRC}---
apiVersion: zeokeel.com/v1
kind: Role
metadata:
  name: manager
  title: 经理
`
    const html = await renderHtml(
      <PermissionMatrixView matrix={permissionMatrix(two)} selected="sales" onToggle={() => {}} onScope={() => {}} />,
    )
    expect(html).toMatch(/data-zk="toolbar"[\s\S]*data-zk="toolbar-filters"[\s\S]*ant-segmented/)
  })
})
