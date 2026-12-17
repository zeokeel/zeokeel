// 视图布局编辑器（第 5.11 节）：类型与专属配置、默认过滤、排序、动作按钮。

import { ArrowDownOutlined, ArrowUpOutlined, DeleteOutlined, PlusOutlined } from '@ant-design/icons'
import type { ObjectResource, ViewResource } from '@zeokeel/schema-types'
import { Alert, Button, Card, Collapse, InputNumber, Select, Space, Table, Typography } from 'antd'
import { resourceOptions } from '../catalog.ts'
import { atPointer } from '../diagnostics.ts'
import { fieldsOf } from '../object.ts'
import {
  columnsOf,
  DETAIL_SECTIONS,
  setColumns,
  setViewProp,
  setViewType,
  VIEW_TYPES,
  type ViewType,
  WIDGET_TYPES,
} from '../view.ts'
import { setAt } from '../yamledit.ts'
import { ListField, NumberField, SelectField, TextField, YamlField } from './controls.tsx'
import { useT } from './i18n.ts'
import type { DesignerProps } from './types.ts'

const SYSTEM_FIELDS = ['id', 'created_at', 'created_by', 'updated_at', 'updated_by', 'owner_id'] as const

export function ViewDesigner({ resource, resources, edit, diagnostics }: DesignerProps<ViewResource>) {
  const t = useT()
  const view = resource.value
  const spec = view.spec
  const obj = resources.find((r) => r.kind === 'Object' && r.name === spec?.object)?.value as unknown as
    | ObjectResource
    | undefined
  const fields = fieldsOf(obj)
  const fieldOpts = fields.map((f) => ({ value: f.name, label: f.title || f.name }))
  const allOpts = [
    ...fieldOpts,
    ...SYSTEM_FIELDS.map((f) => ({ value: f as string, label: t(`designer.systemFields.${f}`) })),
  ]
  const enumOpts = fields.filter((f) => f.type === 'enum').map((f) => ({ value: f.name, label: f.title }))
  const dateOpts = fields
    .filter((f) => f.type === 'date' || f.type === 'datetime')
    .map((f) => ({ value: f.name, label: f.title }))
  const actionOpts = [
    ...(obj?.spec?.stateMachine?.transitions ?? []).map((x) => ({ value: x.name, label: x.title })),
    ...resources
      .filter((r) => r.kind === 'Action' && (r.value.spec as { object?: string } | undefined)?.object === spec?.object)
      .map((r) => ({ value: r.name, label: r.name })),
  ]
  const type = spec?.type
  const errs = atPointer(diagnostics, 'View', view.metadata.name, ['spec'])
  const cols = columnsOf(spec)
  const set = (rel: (string | number)[], v: unknown) => edit((d) => setViewProp(d, rel, v))

  return (
    <div data-testid="view-designer" style={{ maxWidth: 900 }}>
      {errs.map((d) => (
        <Alert
          key={`${d.path}:${d.message}`}
          type={d.severity === 'error' ? 'error' : 'warning'}
          title={`${d.path} ${d.message}`}
          style={{ marginBottom: 8 }}
        />
      ))}
      <Space wrap align="start">
        <SelectField
          label={t('designer.view.object')}
          value={spec?.object}
          options={resourceOptions(resources, 'Object')}
          onCommit={(v) => edit((d) => setAt(d, ['spec', 'object'], v))}
        />
        <SelectField
          label={t('designer.view.type')}
          value={type}
          options={VIEW_TYPES.map((x) => ({ value: x, label: t(`designer.view.types.${x}`) }))}
          onCommit={(v) => v && edit((d) => setViewType(d, v as ViewType, obj))}
        />
      </Space>

      {type === 'table' && (
        <Card size="small" title={t('designer.view.types.table')} style={{ marginBottom: 12 }}>
          <Table
            size="small"
            pagination={false}
            rowKey="field"
            dataSource={cols}
            columns={[
              {
                key: 'field',
                title: t('designer.view.column'),
                render: (_, c) => allOpts.find((o) => o.value === c.field)?.label ?? c.field,
              },
              {
                key: 'width',
                title: t('designer.view.width'),
                width: 120,
                render: (_, c, i) => (
                  <InputNumber
                    size="small"
                    min={40}
                    value={c.width ?? null}
                    placeholder={t('designer.view.widthAuto')}
                    aria-label={t('designer.view.width')}
                    onChange={(w) =>
                      edit((d) =>
                        setColumns(
                          d,
                          cols.map((x, j) => (j === i ? { field: x.field, ...(w ? { width: Number(w) } : {}) } : x)),
                        ),
                      )
                    }
                  />
                ),
              },
              {
                key: 'ops',
                width: 110,
                render: (_, _c, i) => (
                  <Space size={0}>
                    <Button
                      size="small"
                      type="text"
                      icon={<ArrowUpOutlined />}
                      aria-label={t('designer.common.moveUp')}
                      disabled={i === 0}
                      onClick={() => edit((d) => setColumns(d, swap(cols, i, i - 1)))}
                    />
                    <Button
                      size="small"
                      type="text"
                      icon={<ArrowDownOutlined />}
                      aria-label={t('designer.common.moveDown')}
                      disabled={i === cols.length - 1}
                      onClick={() => edit((d) => setColumns(d, swap(cols, i, i + 1)))}
                    />
                    <Button
                      size="small"
                      type="text"
                      icon={<DeleteOutlined />}
                      aria-label={t('designer.common.delete')}
                      onClick={() =>
                        edit((d) =>
                          setColumns(
                            d,
                            cols.filter((_, j) => j !== i),
                          ),
                        )
                      }
                    />
                  </Space>
                ),
              },
            ]}
          />
          <Select
            size="small"
            style={{ width: 240, marginTop: 8 }}
            placeholder={t('designer.view.addColumn')}
            aria-label={t('designer.view.addColumn')}
            value={null}
            options={allOpts.filter((o) => !cols.some((c) => c.field === o.value))}
            onChange={(f: string) => edit((d) => setColumns(d, [...cols, { field: f }]))}
          />
          <Space wrap style={{ marginTop: 8 }}>
            <NumberField
              label={t('designer.view.pageSize')}
              min={1}
              max={200}
              value={spec?.table?.pageSize}
              onCommit={(v) => set(['table', 'pageSize'], v)}
            />
            <ListField
              label={t('designer.view.quickFilters')}
              value={spec?.table?.quickFilters}
              options={fieldOpts}
              onCommit={(v) => set(['table', 'quickFilters'], v)}
            />
          </Space>
        </Card>
      )}

      {type === 'kanban' && (
        <Card size="small" title={t('designer.view.types.kanban')} style={{ marginBottom: 12 }}>
          <SelectField
            label={t('designer.view.groupBy')}
            help={t('designer.view.groupByHelp')}
            value={spec?.kanban?.groupBy}
            options={enumOpts}
            onCommit={(v) => set(['kanban', 'groupBy'], v)}
          />
          <ListField
            label={t('designer.view.card')}
            value={spec?.kanban?.card}
            options={allOpts}
            onCommit={(v) => set(['kanban', 'card'], v)}
          />
        </Card>
      )}

      {type === 'calendar' && (
        <Card size="small" title={t('designer.view.types.calendar')} style={{ marginBottom: 12 }}>
          <Space wrap>
            <SelectField
              label={t('designer.view.startField')}
              value={spec?.calendar?.startField}
              options={dateOpts}
              onCommit={(v) => set(['calendar', 'startField'], v)}
            />
            <SelectField
              label={t('designer.view.endField')}
              value={spec?.calendar?.endField}
              allowClear
              options={dateOpts}
              onCommit={(v) => set(['calendar', 'endField'], v)}
            />
            <SelectField
              label={t('designer.view.titleField')}
              value={spec?.calendar?.titleField}
              allowClear
              options={fieldOpts}
              onCommit={(v) => set(['calendar', 'titleField'], v)}
            />
          </Space>
        </Card>
      )}

      {type === 'detail' && (
        <Card size="small" title={t('designer.view.types.detail')} style={{ marginBottom: 12 }}>
          {(spec?.detail?.sections ?? []).map((s, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: 区块没有稳定标识
            <Space key={i} wrap align="start" style={{ display: 'flex' }}>
              <SelectField
                label={t('designer.view.sectionType')}
                value={s.type}
                options={DETAIL_SECTIONS.map((x) => ({ value: x, label: t(`designer.view.sections.${x}`) }))}
                onCommit={(v) => set(['detail', 'sections', i, 'type'], v)}
              />
              <TextField
                label={t('designer.view.sectionTitle')}
                value={s.title}
                onCommit={(v) => set(['detail', 'sections', i, 'title'], v)}
              />
              {s.type === 'fields' && (
                <ListField
                  label={t('designer.view.fields')}
                  value={s.fields}
                  options={fieldOpts}
                  onCommit={(v) => set(['detail', 'sections', i, 'fields'], v)}
                />
              )}
              {s.type === 'related' && (
                <SelectField
                  label={t('designer.view.relation')}
                  value={s.relation}
                  options={Object.keys(obj?.spec?.relations ?? {}).map((r) => ({ value: r, label: r }))}
                  onCommit={(v) => set(['detail', 'sections', i, 'relation'], v)}
                />
              )}
              <Button
                size="small"
                icon={<DeleteOutlined />}
                aria-label={t('designer.common.delete')}
                onClick={() =>
                  set(
                    ['detail', 'sections'],
                    (spec?.detail?.sections ?? []).filter((_, j) => j !== i),
                  )
                }
              />
            </Space>
          ))}
          <Button
            size="small"
            icon={<PlusOutlined />}
            onClick={() => set(['detail', 'sections'], [...(spec?.detail?.sections ?? []), { type: 'fields' }])}
          >
            {t('designer.view.addSection')}
          </Button>
        </Card>
      )}

      {type === 'dashboard' && (
        <Card size="small" title={t('designer.view.types.dashboard')} style={{ marginBottom: 12 }}>
          {(spec?.dashboard?.widgets ?? []).map((w, i) => (
            <Card
              // biome-ignore lint/suspicious/noArrayIndexKey: 组件没有稳定标识
              key={i}
              size="small"
              type="inner"
              style={{ marginBottom: 8 }}
              title={w.title || `#${i + 1}`}
              extra={
                <Button
                  size="small"
                  icon={<DeleteOutlined />}
                  aria-label={t('designer.common.delete')}
                  onClick={() =>
                    set(
                      ['dashboard', 'widgets'],
                      (spec?.dashboard?.widgets ?? []).filter((_, j) => j !== i),
                    )
                  }
                />
              }
            >
              <Space wrap align="start">
                <SelectField
                  label={t('designer.view.widgetType')}
                  value={w.type}
                  options={WIDGET_TYPES.map((x) => ({ value: x, label: t(`designer.view.widgets.${x}`) }))}
                  onCommit={(v) => set(['dashboard', 'widgets', i, 'type'], v)}
                />
                <TextField
                  label={t('designer.view.widgetTitle')}
                  value={w.title}
                  onCommit={(v) => set(['dashboard', 'widgets', i, 'title'], v)}
                />
              </Space>
              <YamlField
                label={t('designer.view.aggregate')}
                help={t('designer.view.aggregateHelp')}
                value={w.aggregate}
                onCommit={(v) => set(['dashboard', 'widgets', i, 'aggregate'], v ?? {})}
              />
            </Card>
          ))}
          <Button
            size="small"
            icon={<PlusOutlined />}
            onClick={() =>
              set(
                ['dashboard', 'widgets'],
                [
                  ...(spec?.dashboard?.widgets ?? []),
                  { type: 'metric', title: t('designer.view.newWidget'), aggregate: {} },
                ],
              )
            }
          >
            {t('designer.view.addWidget')}
          </Button>
        </Card>
      )}

      {/* 默认过滤条件是查询过滤的写法：收在默认折叠的高级设置中 */}
      <Collapse
        ghost
        size="small"
        style={{ marginBottom: 8 }}
        items={[
          {
            key: 'advanced',
            label: t('designer.view.advanced'),
            children: (
              <YamlField
                label={t('designer.view.filter')}
                help={t('designer.view.filterHelp')}
                value={spec?.filter}
                onCommit={(v) => set(['filter'], v)}
              />
            ),
          },
        ]}
      />
      <Typography.Text strong>{t('designer.view.sort')}</Typography.Text>
      {(spec?.sort ?? []).map((s, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: 排序项按位置编辑
        <Space key={i} style={{ display: 'flex', marginTop: 4 }}>
          <Select
            size="small"
            style={{ width: 220 }}
            value={s.field}
            aria-label={t('designer.view.sortField')}
            options={allOpts}
            onChange={(f: string) => set(['sort', i, 'field'], f)}
          />
          <Select
            size="small"
            style={{ width: 100 }}
            value={s.dir ?? 'asc'}
            aria-label={t('designer.view.sortDir')}
            options={[
              { value: 'asc', label: t('designer.view.asc') },
              { value: 'desc', label: t('designer.view.desc') },
            ]}
            onChange={(dir: string) => set(['sort', i, 'dir'], dir)}
          />
          <Button
            size="small"
            icon={<DeleteOutlined />}
            aria-label={t('designer.common.delete')}
            onClick={() =>
              set(
                ['sort'],
                (spec?.sort ?? []).filter((_, j) => j !== i),
              )
            }
          />
        </Space>
      ))}
      <Button
        size="small"
        icon={<PlusOutlined />}
        style={{ margin: '6px 0 12px' }}
        disabled={(spec?.sort ?? []).length >= 3}
        onClick={() => set(['sort'], [...(spec?.sort ?? []), { field: 'updated_at', dir: 'desc' }])}
      >
        {t('designer.view.addSort')}
      </Button>
      <ListField
        label={t('designer.view.actions')}
        value={spec?.actions}
        options={actionOpts}
        onCommit={(v) => set(['actions'], v)}
      />
    </div>
  )
}

function swap<T>(arr: readonly T[], i: number, j: number): T[] {
  const out = [...arr]
  const a = out[i] as T
  out[i] = out[j] as T
  out[j] = a
  return out
}
