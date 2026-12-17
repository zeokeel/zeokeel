// 导航编辑器（第 5.12 节）：菜单树；菜单项为分组、对象、视图或内置页面。

import { ArrowDownOutlined, ArrowUpOutlined, PlusOutlined } from '@ant-design/icons'
import type { NavigationResource } from '@zeokeel/schema-types'
import { Alert, Button, Card, Col, Popconfirm, Row, Space, Tree } from 'antd'
import type { ReactNode } from 'react'
import { useState } from 'react'
import { resourceOptions } from '../catalog.ts'
import { atPointer } from '../diagnostics.ts'
import {
  addNavItem,
  BUILTINS,
  moveNavItem,
  type NavItem,
  type NavPath,
  navItemAt,
  removeNavItem,
  setNavItem,
} from '../navigation.ts'
import { SelectField, TextField } from './controls.tsx'
import { useT } from './i18n.ts'
import type { DesignerProps } from './types.ts'

type ItemKind = 'group' | 'object' | 'view' | 'builtin'

const kindOf = (i: NavItem): ItemKind => (i.object ? 'object' : i.view ? 'view' : i.builtin ? 'builtin' : 'group')
const key = (p: NavPath) => p.join('.')
const parse = (k: string): NavPath => (k === '' ? [] : k.split('.').map(Number))

interface TreeNode {
  key: string
  title: ReactNode
  children?: TreeNode[]
}

export function NavigationDesigner({ resource, resources, edit, diagnostics }: DesignerProps<NavigationResource>) {
  const t = useT()
  const nav = resource.value
  const items = nav.spec?.items ?? []
  const [selKey, setSelKey] = useState('')
  const path = parse(selKey)
  const item = navItemAt(items, path)
  const objects = resources.filter((r) => r.kind === 'Object')
  const views = resources.filter((r) => r.kind === 'View')
  const titleOf = (i: NavItem): string => {
    if (i.title) return i.title
    const title = (list: typeof objects, n: string) =>
      (list.find((o) => o.name === n)?.value.metadata as { title?: string } | undefined)?.title ?? n
    if (i.object) return title(objects, i.object)
    if (i.view) return title(views, i.view)
    return i.builtin ? t(`designer.nav.builtins.${i.builtin}`) : '?'
  }
  const toTree = (list: readonly NavItem[], parent: NavPath): TreeNode[] =>
    list.map((i, idx) => {
      const p = [...parent, idx]
      const n: TreeNode = { key: key(p), title: `${titleOf(i)} · ${t(`designer.nav.kinds.${kindOf(i)}`)}` }
      if (i.children) n.children = toTree(i.children, p)
      return n
    })
  const errs = atPointer(diagnostics, 'Navigation', nav.metadata.name, ['spec'])
  const { children: _children, ...own } = item ?? {}
  const parentForAdd = item && kindOf(item) === 'group' ? path : path.slice(0, -1)

  return (
    <div data-testid="navigation-designer">
      {errs.map((d) => (
        <Alert
          key={`${d.path}:${d.message}`}
          type={d.severity === 'error' ? 'error' : 'warning'}
          title={`${d.path} ${d.message}`}
          style={{ marginBottom: 8 }}
        />
      ))}
      <Row gutter={16}>
        <Col span={10}>
          <Card
            size="small"
            title={t('designer.nav.menu')}
            extra={
              <Space size={2}>
                <Button
                  size="small"
                  icon={<PlusOutlined />}
                  onClick={() =>
                    edit((d) => addNavItem(d, parentForAdd, { title: t('designer.nav.newGroup'), children: [] }))
                  }
                >
                  {t('designer.nav.addGroup')}
                </Button>
                <Button
                  size="small"
                  icon={<PlusOutlined />}
                  disabled={objects.length === 0}
                  onClick={() => edit((d) => addNavItem(d, parentForAdd, { object: objects[0]?.name ?? '' }))}
                >
                  {t('designer.nav.addItem')}
                </Button>
              </Space>
            }
          >
            <Tree
              defaultExpandAll
              showLine
              selectedKeys={item ? [selKey] : []}
              treeData={toTree(items, [])}
              onSelect={(keys) => setSelKey(keys[0] === undefined ? '' : String(keys[0]))}
            />
          </Card>
        </Col>
        <Col span={14}>
          {item && (
            <Card
              size="small"
              data-testid="nav-item-editor"
              title={titleOf(item)}
              extra={
                <Space size={2}>
                  <Button
                    size="small"
                    icon={<ArrowUpOutlined />}
                    aria-label={t('designer.common.moveUp')}
                    onClick={() => edit((d) => moveNavItem(d, path, -1))}
                  />
                  <Button
                    size="small"
                    icon={<ArrowDownOutlined />}
                    aria-label={t('designer.common.moveDown')}
                    onClick={() => edit((d) => moveNavItem(d, path, 1))}
                  />
                  <Popconfirm
                    title={t('designer.common.confirmDelete')}
                    onConfirm={() => {
                      if (edit((d) => removeNavItem(d, path))) setSelKey('')
                    }}
                  >
                    <Button size="small" danger>
                      {t('designer.common.delete')}
                    </Button>
                  </Popconfirm>
                </Space>
              }
            >
              <SelectField
                label={t('designer.nav.kind')}
                value={kindOf(item)}
                options={(['group', 'object', 'view', 'builtin'] as const).map((k) => ({
                  value: k,
                  label: t(`designer.nav.kinds.${k}`),
                }))}
                onCommit={(k) =>
                  edit((d) =>
                    setNavItem(
                      d,
                      path,
                      k === 'object'
                        ? { object: objects[0]?.name ?? '' }
                        : k === 'view'
                          ? { view: views[0]?.name ?? '' }
                          : k === 'builtin'
                            ? { builtin: 'my_tasks' }
                            : { title: item.title ?? t('designer.nav.newGroup'), children: item.children ?? [] },
                    ),
                  )
                }
              />
              {kindOf(item) === 'object' && (
                <SelectField
                  label={t('designer.nav.kinds.object')}
                  value={item.object}
                  options={resourceOptions(objects, 'Object')}
                  onCommit={(v) => edit((d) => setNavItem(d, path, { ...own, object: v ?? '' }))}
                />
              )}
              {kindOf(item) === 'view' && (
                <SelectField
                  label={t('designer.nav.kinds.view')}
                  value={item.view}
                  options={resourceOptions(views, 'View')}
                  onCommit={(v) => edit((d) => setNavItem(d, path, { ...own, view: v ?? '' }))}
                />
              )}
              {kindOf(item) === 'builtin' && (
                <SelectField
                  label={t('designer.nav.kinds.builtin')}
                  value={item.builtin}
                  options={BUILTINS.map((b) => ({ value: b, label: t(`designer.nav.builtins.${b}`) }))}
                  onCommit={(v) => edit((d) => setNavItem(d, path, { ...own, builtin: v as NavItem['builtin'] }))}
                />
              )}
              <TextField
                label={t('designer.nav.title')}
                value={item.title}
                onCommit={(v) => edit((d) => setNavItem(d, path, { ...own, title: v || undefined }))}
              />
              <TextField
                label={t('designer.nav.icon')}
                code
                value={item.icon}
                onCommit={(v) => edit((d) => setNavItem(d, path, { ...own, icon: v || undefined }))}
              />
            </Card>
          )}
        </Col>
      </Row>
    </div>
  )
}
