// 对象建模器（第 5.5 节）：字段列表、字段编辑、对象级校验规则、状态机、反向关系与索引、其他设置。

import { ArrowDownOutlined, ArrowUpOutlined, PlusOutlined } from '@ant-design/icons'
import type { ObjectResource } from '@zeokeel/schema-types'
import { StatusTag } from '@zeokeel/ui'
import { Badge, Button, Col, Input, Row, Select, Space, Table, Tabs, Typography } from 'antd'
import { useState } from 'react'
import { resourceOptions } from '../catalog.ts'
import { atPointer } from '../diagnostics.ts'
import { GENERATED_VERBS, toApiName } from '../names.ts'
import { addField, fieldPath, fieldsOf, LOGICAL_TYPES, type LogicalType, moveField, setValidations } from '../object.ts'
import { setAt, uniqueName } from '../yamledit.ts'
import { ListField, SelectField, SwitchField, YamlField } from './controls.tsx'
import { FieldEditor } from './FieldEditor.tsx'
import { useT } from './i18n.ts'
import { StateMachineDesigner } from './StateMachineDesigner.tsx'
import type { DesignerProps } from './types.ts'
import { ValidationsEditor } from './ValidationsEditor.tsx'

export function ObjectDesigner({
  resource,
  resources,
  edit,
  editSource,
  onManualRefs,
  diagnostics,
}: DesignerProps<ObjectResource>) {
  const t = useT()
  const obj = resource.value
  const fields = fieldsOf(obj)
  const [selected, setSelected] = useState<string | undefined>(fields[0]?.name)
  const [newType, setNewType] = useState<LogicalType>('text')
  const [newTitle, setNewTitle] = useState('')
  const objects = resources.filter((r) => r.kind === 'Object').map((r) => r.name)
  const objectTitles = Object.fromEntries(resourceOptions(resources, 'Object').map((o) => [o.value, o.label]))
  const name = obj.metadata.name
  const errCount = (f: string) => atPointer(diagnostics, 'Object', name, fieldPath(f)).length
  const current = fields.find((f) => f.name === selected)

  const add = () => {
    const fname = uniqueName(
      toApiName(newTitle, 'field'),
      fields.map((f) => f.name),
    )
    if (edit((d) => addField(d, fname, newType, newTitle || fname))) {
      setSelected(fname)
      setNewTitle('')
    }
  }

  const fieldsTab = (
    // 中等宽度（< 1200，如 1024 宽的工作室）字段表占整行、属性面板下沉，避免表格挤压把标识拆成两行（ADR-140）
    <Row gutter={[16, 16]}>
      <Col xs={24} xl={11}>
        <Space style={{ marginBottom: 8 }} wrap>
          <Input
            size="small"
            style={{ width: 140 }}
            placeholder={t('designer.field.title')}
            aria-label={t('designer.field.title')}
            value={newTitle}
            onChange={(e) => setNewTitle(e.target.value)}
            onPressEnter={add}
          />
          <Select
            size="small"
            style={{ width: 140 }}
            value={newType}
            aria-label={t('designer.field.type')}
            onChange={setNewType}
            options={LOGICAL_TYPES.map((x) => ({ value: x, label: t(`designer.types.${x}`) }))}
          />
          <Button size="small" type="primary" icon={<PlusOutlined />} onClick={add}>
            {t('designer.field.add')}
          </Button>
        </Space>
        <Table
          size="small"
          rowKey="name"
          pagination={false}
          dataSource={fields}
          rowClassName={(r) => (r.name === selected ? 'ant-table-row-selected' : '')}
          onRow={(r) => ({ onClick: () => setSelected(r.name), style: { cursor: 'pointer' } })}
          columns={[
            {
              key: 'name',
              title: t('designer.field.column'),
              render: (_, f) => (
                <Space orientation="vertical" size={0}>
                  <Badge count={errCount(f.name)} size="small" offset={[8, 0]}>
                    <Typography.Text strong>{f.title}</Typography.Text>
                  </Badge>
                  <Typography.Text
                    type="secondary"
                    code
                    style={{ fontSize: 11, wordBreak: 'keep-all', whiteSpace: 'nowrap' }}
                  >
                    {f.name}
                  </Typography.Text>
                </Space>
              ),
            },
            {
              key: 'type',
              title: t('designer.field.type'),
              render: (_, f) => (
                <Space size={2} wrap>
                  <StatusTag tone={f.type ? 'neutral' : 'error'}>
                    {f.type ? t(`designer.types.${f.type}`) : '?'}
                  </StatusTag>
                  {f.ref && (
                    <StatusTag tone="accent">{`→ ${f.refApp ? `${f.refApp}/${f.ref}` : (objectTitles[f.ref] ?? f.ref)}`}</StatusTag>
                  )}
                  {f.computed && (
                    <StatusTag tone="processing">{t(`designer.field.computedKinds.${f.computed}`)}</StatusTag>
                  )}
                </Space>
              ),
            },
            {
              key: 'flags',
              title: t('designer.field.required'),
              width: 64,
              align: 'center',
              // 规范的必填标记：红色星号（与表单的必填标记一致），不用橙色 ✓
              render: (_, f) =>
                f.required ? (
                  <span
                    data-zk="required-mark"
                    role="img"
                    aria-label={t('designer.field.required')}
                    style={{ color: 'var(--zk-color-error, #ff4d4f)', fontWeight: 600 }}
                  >
                    *
                  </span>
                ) : null,
            },
            {
              key: 'move',
              width: 64,
              render: (_, f) => (
                <Space size={0}>
                  <Button
                    size="small"
                    type="text"
                    icon={<ArrowUpOutlined />}
                    aria-label={t('designer.common.moveUp')}
                    onClick={(e) => {
                      e.stopPropagation()
                      edit((d) => moveField(d, f.name, -1))
                    }}
                  />
                  <Button
                    size="small"
                    type="text"
                    icon={<ArrowDownOutlined />}
                    aria-label={t('designer.common.moveDown')}
                    onClick={(e) => {
                      e.stopPropagation()
                      edit((d) => moveField(d, f.name, 1))
                    }}
                  />
                </Space>
              ),
            },
          ]}
        />
      </Col>
      <Col xs={24} xl={13}>
        {current ? (
          <FieldEditor
            key={current.name}
            obj={obj}
            field={current.name}
            objects={objects}
            objectTitles={objectTitles}
            edit={edit}
            {...(editSource ? { editSource } : {})}
            {...(onManualRefs ? { onManualRefs } : {})}
            diagnostics={diagnostics}
            onRenamed={setSelected}
            onRemoved={() => setSelected(undefined)}
          />
        ) : (
          <Typography.Text type="secondary">{t('designer.field.selectHint')}</Typography.Text>
        )}
      </Col>
    </Row>
  )

  const fieldOpts = fields.map((f) => ({ value: f.name, label: f.title || f.name }))
  const settingsTab = (
    <div style={{ maxWidth: 640 }}>
      <SelectField
        label={t('designer.object.titleField')}
        value={obj.spec.titleField}
        options={fieldOpts}
        onCommit={(v) => edit((d) => setAt(d, ['spec', 'titleField'], v))}
        error={atPointer(diagnostics, 'Object', name, ['spec', 'titleField'])[0]?.message}
      />
      <YamlField
        label={t('designer.object.relations')}
        help={t('designer.object.relationsHelp')}
        value={obj.spec.relations}
        onCommit={(v) => edit((d) => setAt(d, ['spec', 'relations'], v ?? undefined))}
        error={atPointer(diagnostics, 'Object', name, ['spec', 'relations'])[0]?.message}
      />
      <YamlField
        label={t('designer.object.indexes')}
        help={t('designer.object.indexesHelp')}
        value={obj.spec.indexes}
        onCommit={(v) => edit((d) => setAt(d, ['spec', 'indexes'], v ?? undefined))}
        error={atPointer(diagnostics, 'Object', name, ['spec', 'indexes'])[0]?.message}
      />
      <ListField
        label={t('designer.object.searchFields')}
        value={obj.spec.search?.fields}
        options={fieldOpts}
        onCommit={(v) => edit((d) => setAt(d, ['spec', 'search'], v.length ? { fields: v } : undefined))}
      />
      <ListField
        label={t('designer.object.disabled')}
        help={t('designer.object.disabledHelp')}
        value={obj.spec.capabilities?.disabled}
        options={GENERATED_VERBS.filter((v) => v !== 'query' && v !== 'get').map((v) => ({ value: v, label: v }))}
        onCommit={(v) => edit((d) => setAt(d, ['spec', 'capabilities'], v.length ? { disabled: v } : undefined))}
      />
      <SelectField
        label={t('designer.object.mcpTier')}
        value={obj.spec.mcp?.tier}
        allowClear
        options={['core', 'extended', 'hidden'].map((x) => ({ value: x, label: x }))}
        onCommit={(v) => edit((d) => setAt(d, ['spec', 'mcp', 'tier'], v))}
      />
      <SwitchField
        label={t('designer.object.history')}
        value={obj.spec.history ?? true}
        onCommit={(v) => edit((d) => setAt(d, ['spec', 'history'], v ? undefined : false))}
      />
    </div>
  )

  const slaTab = (
    <div style={{ maxWidth: 640 }}>
      <YamlField
        label={t('designer.object.sla')}
        help={t('designer.object.slaHelp')}
        value={obj.spec.sla}
        onCommit={(v) => edit((d) => setAt(d, ['spec', 'sla'], v ?? undefined))}
        error={atPointer(diagnostics, 'Object', name, ['spec', 'sla'])[0]?.message}
      />
      <YamlField
        label={t('designer.object.company')}
        help={t('designer.object.companyHelp')}
        value={obj.spec.company}
        onCommit={(v) => edit((d) => setAt(d, ['spec', 'company'], v ?? undefined))}
        error={atPointer(diagnostics, 'Object', name, ['spec', 'company'])[0]?.message}
      />
    </div>
  )

  return (
    <Tabs
      items={[
        { key: 'fields', label: t('designer.object.fields'), children: fieldsTab },
        {
          key: 'validations',
          label: t('designer.object.validations'),
          children: (
            <div style={{ maxWidth: 720 }}>
              <ValidationsEditor
                rules={obj.spec.schema['x-zeokeel-validations'] ?? []}
                onChange={(r) => edit((d) => setValidations(d, ['spec', 'schema'], r))}
              />
            </div>
          ),
        },
        {
          key: 'stateMachine',
          label: t('designer.object.stateMachine'),
          children: <StateMachineDesigner obj={obj} resources={resources} edit={edit} diagnostics={diagnostics} />,
        },
        { key: 'sla', label: t('designer.object.slaGroup'), children: slaTab },
        { key: 'settings', label: t('designer.object.settings'), children: settingsTab },
      ]}
    />
  )
}
