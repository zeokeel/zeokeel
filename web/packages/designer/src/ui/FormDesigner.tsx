// 表单布局编辑器（第 5.10 节，JSON Forms UI Schema）：元素树、未使用字段、元素属性与显隐规则。

import { ArrowDownOutlined, ArrowUpOutlined, EyeOutlined, PlusOutlined } from '@ant-design/icons'
import type { FormResource, ObjectResource } from '@zeokeel/schema-types'
import { EmptyState, StatusTag } from '@zeokeel/ui'
import { Alert, Button, Card, Col, Popconfirm, Row, Select, Space, Tree, Typography } from 'antd'
import { useState } from 'react'
import { atPointer } from '../diagnostics.ts'
import {
  addElement,
  type ElementPath,
  elementAt,
  fieldOfScope,
  isLayout,
  LAYOUT_TYPES,
  moveElement,
  RULE_EFFECTS,
  removeElement,
  scopeOf,
  setElementProp,
  type UIElement,
  unusedFields,
} from '../form.ts'
import { fieldsOf } from '../object.ts'
import { setAt } from '../yamledit.ts'
import { ListField, SelectField, TextField, YamlField } from './controls.tsx'
import { FormPreview } from './FormPreview.tsx'
import { useT } from './i18n.ts'
import type { DesignerProps } from './types.ts'

const key = (p: ElementPath) => (p.length ? p.join('.') : 'root')
const parseKey = (k: string): ElementPath => (k === 'root' ? [] : k.split('.').map(Number))

interface TreeNode {
  key: string
  title: React.ReactNode
  children?: TreeNode[]
}

function toTree(el: UIElement, path: ElementPath, titleOf: (f: string) => string): TreeNode {
  const f = fieldOfScope(el.scope)
  const label =
    el.type === 'Control'
      ? `${f ? titleOf(f) : (el.scope ?? '?')}`
      : `${el.type}${typeof el.label === 'string' ? `: ${el.label}` : ''}${el.type === 'Label' && el.text ? `: ${el.text}` : ''}`
  const node: TreeNode = {
    key: key(path),
    title: (
      <span>
        {label} {el.rule && <StatusTag tone="accent">{el.rule.effect}</StatusTag>}
      </span>
    ),
  }
  if (el.elements) node.children = el.elements.map((c, i) => toTree(c, [...path, i], titleOf))
  return node
}

export function FormDesigner({ resource, resources, edit, diagnostics }: DesignerProps<FormResource>) {
  const t = useT()
  const form = resource.value
  const [selKey, setSelKey] = useState('root')
  const [newLayout, setNewLayout] = useState<string>('Group')
  const [preview, setPreview] = useState(false)
  const timeZone = (resources.find((r) => r.kind === 'Application')?.value.spec as { timezone?: string } | undefined)
    ?.timezone
  const obj = resources.find((r) => r.kind === 'Object' && r.name === form.spec?.object)?.value as unknown as
    | ObjectResource
    | undefined
  const fields = fieldsOf(obj)
  const titleOf = (f: string) => fields.find((x) => x.name === f)?.title ?? f
  const ui = form.spec?.uischema
  const path = parseKey(selKey)
  const sel = elementAt(ui, path)
  // 选中元素被删除时回到根
  const selPath = sel ? path : []
  const selEl = sel ?? ui
  const target = selEl && isLayout(selEl.type) ? selPath : selPath.slice(0, -1)
  const unused = unusedFields(obj, ui)
  const errs = atPointer(diagnostics, 'Form', form.metadata.name, ['spec'])

  return (
    <div data-testid="form-designer">
      {errs.map((d) => (
        <Alert
          key={`${d.path}:${d.message}`}
          type={d.severity === 'error' ? 'error' : 'warning'}
          title={`${d.path} ${d.message}`}
          style={{ marginBottom: 8 }}
        />
      ))}
      <Space style={{ marginBottom: 8 }}>
        <Button
          size="small"
          data-action="preview"
          icon={<EyeOutlined />}
          type={preview ? 'primary' : 'default'}
          onClick={() => setPreview((v) => !v)}
        >
          {t('designer.form.preview')}
        </Button>
      </Space>
      {preview && obj && (
        <Card size="small" title={t('designer.form.preview')} style={{ marginBottom: 12 }}>
          <FormPreview
            object={obj.metadata.name}
            schema={obj.spec.schema as unknown as Record<string, unknown>}
            uischema={ui}
            {...(timeZone ? { timeZone } : {})}
            purpose={(form.spec?.purpose?.[0] as 'create' | 'edit' | 'view' | undefined) ?? 'create'}
          />
        </Card>
      )}
      <Space wrap align="start">
        <SelectField
          label={t('designer.form.object')}
          value={form.spec?.object}
          options={resources.filter((r) => r.kind === 'Object').map((r) => ({ value: r.name, label: r.name }))}
          onCommit={(v) => edit((d) => setAt(d, ['spec', 'object'], v))}
        />
        <ListField
          label={t('designer.form.purpose')}
          value={form.spec?.purpose}
          options={['create', 'edit', 'view'].map((x) => ({ value: x, label: t(`designer.form.purposes.${x}`) }))}
          onCommit={(v) => edit((d) => setAt(d, ['spec', 'purpose'], v.length ? v : undefined))}
        />
      </Space>
      <Row gutter={16}>
        <Col span={10}>
          <Card size="small" title={t('designer.form.layout')}>
            {ui ? (
              <Tree
                defaultExpandAll
                showLine
                selectedKeys={[key(selPath)]}
                treeData={[toTree(ui, [], titleOf)]}
                onSelect={(keys) => keys[0] !== undefined && setSelKey(String(keys[0]))}
              />
            ) : (
              <EmptyState size="inline" illustration="list" title={t('zk.empty.noData')} />
            )}
          </Card>
          <Card size="small" title={t('designer.form.palette')} style={{ marginTop: 12 }}>
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              {t('designer.form.addTo', { target: target.length ? key(target) : 'root' })}
            </Typography.Text>
            <div style={{ marginTop: 6 }}>
              {unused.map((f) => (
                <Button
                  key={f.name}
                  size="small"
                  icon={<PlusOutlined />}
                  style={{ margin: '0 6px 6px 0' }}
                  onClick={() => edit((d) => addElement(d, target, { type: 'Control', scope: scopeOf(f.name) }))}
                >
                  {f.title}
                </Button>
              ))}
              {unused.length === 0 && <Typography.Text type="secondary">{t('designer.form.allUsed')}</Typography.Text>}
            </div>
            <Space style={{ marginTop: 6 }}>
              <Select
                size="small"
                style={{ width: 160 }}
                value={newLayout}
                aria-label={t('designer.form.layoutType')}
                onChange={setNewLayout}
                options={[...LAYOUT_TYPES, 'Label'].map((x) => ({ value: x, label: x }))}
              />
              <Button
                size="small"
                onClick={() =>
                  edit((d) =>
                    addElement(
                      d,
                      target,
                      newLayout === 'Label'
                        ? { type: 'Label', text: t('designer.form.newLabel') }
                        : newLayout === 'Group' || newLayout === 'Category'
                          ? { type: newLayout as UIElement['type'], label: t('designer.form.newGroup'), elements: [] }
                          : { type: newLayout as UIElement['type'], elements: [] },
                    ),
                  )
                }
              >
                {t('designer.form.addLayout')}
              </Button>
            </Space>
          </Card>
        </Col>
        <Col span={14}>
          {selEl && (
            <Card
              size="small"
              data-testid="element-editor"
              title={`${selEl.type} (${key(selPath)})`}
              extra={
                selPath.length > 0 && (
                  <Space size={2}>
                    <Button
                      size="small"
                      icon={<ArrowUpOutlined />}
                      aria-label={t('designer.common.moveUp')}
                      onClick={() => {
                        if (edit((d) => moveElement(d, selPath, -1)) && (selPath.at(-1) ?? 0) > 0)
                          setSelKey(key([...selPath.slice(0, -1), (selPath.at(-1) ?? 0) - 1]))
                      }}
                    />
                    <Button
                      size="small"
                      icon={<ArrowDownOutlined />}
                      aria-label={t('designer.common.moveDown')}
                      onClick={() => edit((d) => moveElement(d, selPath, 1))}
                    />
                    <Popconfirm
                      title={t('designer.common.confirmDelete')}
                      onConfirm={() => {
                        if (edit((d) => removeElement(d, selPath))) setSelKey(key(selPath.slice(0, -1)))
                      }}
                    >
                      <Button size="small" danger>
                        {t('designer.common.delete')}
                      </Button>
                    </Popconfirm>
                  </Space>
                )
              }
            >
              {selPath.length === 0 && (
                <SelectField
                  label={t('designer.form.rootType')}
                  value={selEl.type}
                  options={['VerticalLayout', 'HorizontalLayout', 'Categorization'].map((x) => ({
                    value: x,
                    label: x,
                  }))}
                  onCommit={(v) => edit((d) => setElementProp(d, [], 'type', v))}
                />
              )}
              {selEl.type === 'Control' && (
                <SelectField
                  label={t('designer.form.field')}
                  value={fieldOfScope(selEl.scope)}
                  options={fields.map((f) => ({ value: f.name, label: `${f.title} (${f.name})` }))}
                  onCommit={(v) => v && edit((d) => setElementProp(d, selPath, 'scope', scopeOf(v)))}
                />
              )}
              {(selEl.type === 'Control' || selEl.type === 'Group' || selEl.type === 'Category') && (
                <TextField
                  label={t('designer.form.label')}
                  value={typeof selEl.label === 'string' ? selEl.label : undefined}
                  onCommit={(v) => edit((d) => setElementProp(d, selPath, 'label', v))}
                />
              )}
              {selEl.type === 'Label' && (
                <TextField
                  label={t('designer.form.text')}
                  value={selEl.text}
                  onCommit={(v) => edit((d) => setElementProp(d, selPath, 'text', v))}
                />
              )}
              <SelectField
                label={t('designer.form.ruleEffect')}
                value={selEl.rule?.effect}
                allowClear
                options={RULE_EFFECTS.map((x) => ({ value: x, label: x }))}
                onCommit={(v) =>
                  edit((d) =>
                    setElementProp(
                      d,
                      selPath,
                      'rule',
                      v
                        ? {
                            effect: v,
                            condition: selEl.rule?.condition ?? { type: 'x-zeokeel-cel', expression: 'true' },
                          }
                        : undefined,
                    ),
                  )
                }
              />
              {selEl.rule && selEl.rule.condition.type === 'x-zeokeel-cel' && (
                <TextField
                  label={t('designer.form.celCondition')}
                  code
                  multiline
                  value={selEl.rule.condition.expression}
                  help={t('designer.form.celHelp')}
                  onCommit={(v) =>
                    edit((d) =>
                      setElementProp(d, selPath, 'rule', {
                        ...selEl.rule,
                        condition: { type: 'x-zeokeel-cel', expression: v },
                      }),
                    )
                  }
                />
              )}
              {selEl.rule && (
                <YamlField
                  label={t('designer.form.condition')}
                  help={t('designer.form.conditionHelp')}
                  value={selEl.rule.condition}
                  onCommit={(v) =>
                    v && edit((d) => setElementProp(d, selPath, 'rule', { ...selEl.rule, condition: v }))
                  }
                />
              )}
              <YamlField
                label={t('designer.form.options')}
                value={selEl.options}
                onCommit={(v) => edit((d) => setElementProp(d, selPath, 'options', v))}
              />
            </Card>
          )}
        </Col>
      </Row>
    </div>
  )
}
