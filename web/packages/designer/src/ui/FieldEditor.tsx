// 字段编辑面板：名称、显示名、逻辑类型、必填、约束、类型专属设置、计算、界面提示、字段级规则（第 5.5.2–5.5.6 节）。
import type { ObjectResource } from '@zeokeel/schema-types'
import { Button, Collapse, Divider, Popconfirm, Space, Typography } from 'antd'
import { atPointer, type LocalDiagnostic } from '../diagnostics.ts'
import {
  allowedConstraints,
  type EnumOption,
  enumOptions,
  type FieldSchema,
  fieldPath,
  LOGICAL_TYPES,
  type LogicalType,
  logicalType,
  removeField,
  setEnumOptions,
  setFieldProp,
  setFieldType,
  setRequired,
  setValidations,
} from '../object.ts'
import type { ManualRef } from '../references.ts'
import type { YamlDoc } from '../source.ts'
import { ListField, NumberField, SelectField, SwitchField, TextField, YamlField } from './controls.tsx'
import { useT } from './i18n.ts'
import { renameFieldVia } from './rename.ts'
import { ValidationsEditor } from './ValidationsEditor.tsx'

export interface FieldEditorProps {
  obj: ObjectResource
  field: string
  /** 本应用的对象名（ref 目标）。 */
  objects: readonly string[]
  /** 对象的显示名（选择框按显示名列出；没有时显示程序名）。 */
  objectTitles?: Readonly<Record<string, string>>
  edit: (fn: (doc: YamlDoc) => void) => boolean
  /** 给出时改名同步其他资源中的引用（表单、视图、规则、流程等）。 */
  editSource?: (fn: (text: string) => string) => boolean
  /** 改名后需要手动确认的引用位置。 */
  onManualRefs?: (refs: ManualRef[]) => void
  diagnostics: readonly LocalDiagnostic[]
  onRenamed: (name: string) => void
  onRemoved: () => void
}

export function EnumOptionsEditor({
  options,
  onChange,
}: {
  options: readonly EnumOption[]
  onChange: (o: EnumOption[]) => void
}) {
  const t = useT()
  return (
    <YamlField
      label={t('designer.field.options')}
      help={t('designer.field.optionsHelp')}
      value={options.map((o) => ({ [o.value]: o.title }))}
      onCommit={(v) => {
        const list = Array.isArray(v) ? v : []
        onChange(
          list.flatMap((item) => {
            if (item && typeof item === 'object') {
              const [k, title] = Object.entries(item as Record<string, unknown>)[0] ?? []
              return k === undefined ? [] : [{ value: k, title: String(title ?? k) }]
            }
            return item === null || item === undefined ? [] : [{ value: String(item), title: String(item) }]
          }),
        )
      }}
    />
  )
}

export function FieldEditor({
  obj,
  field,
  objects,
  objectTitles,
  edit,
  editSource,
  onManualRefs,
  diagnostics,
  onRenamed,
  onRemoved,
}: FieldEditorProps) {
  const t = useT()
  const s = obj.spec.schema.properties?.[field] as FieldSchema | undefined
  if (!s) return null
  const type = logicalType(s)
  const required = (obj.spec.schema.required ?? []).includes(field)
  const name = obj.metadata.name
  const errs = atPointer(diagnostics, 'Object', name, fieldPath(field))
  const errOf = (key: string) => errs.find((d) => d.path.endsWith(`/${key}`) || d.path.includes(`/${key}/`))?.message
  const set = (key: string, v: unknown) => edit((d) => setFieldProp(d, field, key, v))
  const constraints = allowedConstraints(type)
  const ref = s['x-zeokeel-ref']
  const file = s['x-zeokeel-file']
  const rollup = s['x-zeokeel-rollup']
  const auto = s['x-zeokeel-autonumber']
  const ui = s['x-zeokeel-ui']
  const relations = Object.keys(obj.spec.relations ?? {})

  return (
    <div data-testid="field-editor">
      <Space style={{ marginBottom: 8 }}>
        <Typography.Text strong>{s.title ?? field}</Typography.Text>
      </Space>
      {errs.map((d) => (
        <Typography.Paragraph key={`${d.path}:${d.message}`} type={d.severity === 'error' ? 'danger' : 'warning'}>
          {d.message}
        </Typography.Paragraph>
      ))}
      <TextField
        label={t('designer.field.name')}
        code
        value={field}
        help={t('designer.field.nameHelp')}
        onCommit={(v) => {
          if (renameFieldVia({ edit, editSource }, obj.metadata.name, field, v, onManualRefs)) onRenamed(v)
        }}
      />
      {/* 稳定 ID 是内部标识，只在 "高级" 折叠区中查看（ADR-132） */}
      {s['x-zeokeel-id'] && (
        <div data-zk="field-advanced" style={{ marginBottom: 8 }}>
          <Collapse
            ghost
            size="small"
            items={[
              {
                key: 'id',
                label: t('designer.field.advanced'),
                children: (
                  <Typography.Text type="secondary">
                    {t('designer.field.stableId')}
                    <Typography.Text code copyable>
                      {s['x-zeokeel-id']}
                    </Typography.Text>
                  </Typography.Text>
                ),
              },
            ]}
          />
        </div>
      )}
      <TextField
        label={t('designer.field.title')}
        value={s.title}
        onCommit={(v) => set('title', v)}
        error={errOf('title')}
      />
      <TextField
        label={t('designer.field.description')}
        multiline
        value={s.description}
        onCommit={(v) => set('description', v)}
      />
      <SelectField
        label={t('designer.field.type')}
        value={type}
        options={LOGICAL_TYPES.map((x) => ({ value: x, label: `${t(`designer.types.${x}`)} (${x})` }))}
        onCommit={(v) => v && edit((d) => setFieldType(d, field, v as LogicalType))}
        error={errOf('x-zeokeel-type') ?? (type ? undefined : t('designer.field.typeRequired'))}
      />
      <Space wrap>
        <SwitchField
          label={t('designer.field.required')}
          value={required}
          onCommit={(v) => edit((d) => setRequired(d, field, v))}
        />
        <SwitchField
          label={t('designer.field.readOnly')}
          value={s.readOnly}
          onCommit={(v) => set('readOnly', v || undefined)}
        />
        <SwitchField
          label={t('designer.field.sensitive')}
          value={s['x-zeokeel-sensitive']}
          onCommit={(v) => set('x-zeokeel-sensitive', v || undefined)}
        />
        <SwitchField
          label={t('designer.field.notNull')}
          value={s['x-zeokeel-db']?.notNull}
          onCommit={(v) => set('x-zeokeel-db', v ? { notNull: true } : undefined)}
        />
      </Space>

      {(type === 'enum' || type === 'multienum') && (
        <EnumOptionsEditor
          options={enumOptions(s)}
          onChange={(o) =>
            edit((d) => setEnumOptions(d, type === 'enum' ? fieldPath(field) : [...fieldPath(field), 'items'], o))
          }
        />
      )}

      {(type === 'ref' || type === 'multiref') && (
        <>
          <SelectField
            label={t('designer.field.refObject')}
            value={ref?.object || undefined}
            options={objects.map((o) => ({ value: o, label: objectTitles?.[o] ?? o }))}
            onCommit={(v) => set('x-zeokeel-ref', { ...ref, object: v ?? '' })}
            error={errOf('x-zeokeel-ref')}
          />
          <TextField
            label={t('designer.field.refApp')}
            code
            value={ref?.app}
            onCommit={(v) => {
              const next: Record<string, unknown> = { ...ref, object: ref?.object ?? '' }
              if (v) {
                next.app = v
                delete next.onDelete // 跨应用引用不可配置 onDelete（第 5.5.3 节）
              } else delete next.app
              set('x-zeokeel-ref', next)
            }}
          />
          {!ref?.app && type === 'ref' && (
            <SelectField
              label={t('designer.field.onDelete')}
              value={ref?.onDelete}
              allowClear
              options={['restrict', 'setNull', 'cascade'].map((x) => ({
                value: x,
                label: t(`designer.field.onDeletes.${x}`),
              }))}
              onCommit={(v) => {
                const next: Record<string, unknown> = { ...ref, object: ref?.object ?? '' }
                if (v) next.onDelete = v
                else delete next.onDelete
                set('x-zeokeel-ref', next)
              }}
            />
          )}
        </>
      )}

      {(type === 'decimal' || type === 'money') && (
        <Space>
          <NumberField
            label={t('designer.field.precision')}
            min={1}
            max={1000}
            value={s['x-zeokeel-precision']}
            onCommit={(v) => set('x-zeokeel-precision', v)}
          />
          <NumberField
            label={t('designer.field.scale')}
            min={0}
            max={1000}
            value={s['x-zeokeel-scale']}
            onCommit={(v) => set('x-zeokeel-scale', v)}
          />
        </Space>
      )}

      {(type === 'file' || type === 'multifile') && (
        <>
          <ListField
            label={t('designer.field.accept')}
            value={file?.accept}
            onCommit={(v) => set('x-zeokeel-file', { ...file, accept: v.length ? v : undefined })}
          />
          <TextField
            label={t('designer.field.maxSize')}
            placeholder="20MiB"
            value={file?.maxSize}
            onCommit={(v) => set('x-zeokeel-file', { ...file, maxSize: v || undefined })}
          />
          {type === 'multifile' && (
            <NumberField
              label={t('designer.field.maxCount')}
              min={1}
              value={file?.maxCount}
              onCommit={(v) => set('x-zeokeel-file', { ...file, maxCount: v })}
            />
          )}
        </>
      )}

      {type === 'autonumber' && (
        <Space wrap>
          <TextField
            label={t('designer.field.autonumberFormat')}
            code
            placeholder="OPP-{yyyy}-{seq:6}"
            value={auto?.format}
            onCommit={(v) => set('x-zeokeel-autonumber', { ...auto, format: v })}
            error={errOf('x-zeokeel-autonumber')}
          />
          <SelectField
            label={t('designer.field.autonumberReset')}
            value={auto?.reset}
            allowClear
            options={['never', 'yearly', 'monthly'].map((x) => ({ value: x, label: x }))}
            onCommit={(v) => set('x-zeokeel-autonumber', { ...auto, format: auto?.format ?? '', reset: v })}
          />
        </Space>
      )}

      {constraints.length > 0 && (
        <>
          <Divider titlePlacement="start" plain>
            {t('designer.field.constraints')}
          </Divider>
          <Space wrap>
            {constraints.map((k) =>
              k === 'pattern' ? (
                <TextField key={k} label={k} code value={s.pattern} onCommit={(v) => set(k, v)} error={errOf(k)} />
              ) : k === 'uniqueItems' ? (
                <SwitchField key={k} label={k} value={s.uniqueItems} onCommit={(v) => set(k, v || undefined)} />
              ) : (
                <NumberField
                  key={k}
                  label={k}
                  value={(s as Record<string, number | undefined>)[k]}
                  onCommit={(v) => set(k, v)}
                  error={errOf(k)}
                />
              ),
            )}
          </Space>
        </>
      )}
      <YamlField
        label={t('designer.field.default')}
        value={s.default}
        onCommit={(v) => set('default', v)}
        error={errOf('default')}
      />

      <Divider titlePlacement="start" plain>
        {t('designer.field.computed')}
      </Divider>
      <TextField
        label={t('designer.field.formula')}
        code
        multiline
        value={s['x-zeokeel-formula']}
        help={t('designer.field.formulaHelp')}
        onCommit={(v) =>
          edit((d) => {
            setFieldProp(d, field, 'x-zeokeel-formula', v)
            if (v) setFieldProp(d, field, 'readOnly', true)
          })
        }
        error={errOf('x-zeokeel-formula')}
      />
      <Space wrap>
        <SelectField
          label={t('designer.field.rollupRelation')}
          value={rollup?.relation}
          allowClear
          options={relations.map((r) => ({ value: r, label: r }))}
          onCommit={(v) =>
            edit((d) => {
              if (!v) return setFieldProp(d, field, 'x-zeokeel-rollup', undefined)
              setFieldProp(d, field, 'x-zeokeel-rollup', { aggregate: 'count', ...rollup, relation: v })
              setFieldProp(d, field, 'readOnly', true)
            })
          }
        />
        {rollup && (
          <>
            <SelectField
              label={t('designer.field.rollupAggregate')}
              value={rollup.aggregate}
              options={['count', 'sum', 'min', 'max', 'avg'].map((x) => ({ value: x, label: x }))}
              onCommit={(v) => set('x-zeokeel-rollup', { ...rollup, aggregate: v })}
            />
            <TextField
              label={t('designer.field.rollupField')}
              code
              value={rollup.field}
              onCommit={(v) => set('x-zeokeel-rollup', { ...rollup, field: v || undefined })}
            />
            <TextField
              label={t('designer.field.rollupFilter')}
              code
              value={rollup.filter}
              onCommit={(v) => set('x-zeokeel-rollup', { ...rollup, filter: v || undefined })}
            />
          </>
        )}
      </Space>
      {rollup && errOf('x-zeokeel-rollup') && (
        <Typography.Text type="danger">{errOf('x-zeokeel-rollup')}</Typography.Text>
      )}

      <Divider titlePlacement="start" plain>
        {t('designer.field.ui')}
      </Divider>
      <Space wrap>
        <TextField
          label={t('designer.field.widget')}
          code
          value={ui?.widget}
          onCommit={(v) => set('x-zeokeel-ui', { ...ui, widget: v || undefined })}
        />
        <TextField
          label={t('designer.field.placeholder')}
          value={ui?.placeholder}
          onCommit={(v) => set('x-zeokeel-ui', { ...ui, placeholder: v || undefined })}
        />
        <TextField
          label={t('designer.field.help')}
          value={ui?.help}
          onCommit={(v) => set('x-zeokeel-ui', { ...ui, help: v || undefined })}
        />
      </Space>

      <Divider titlePlacement="start" plain>
        {t('designer.validation.fieldTitle')}
      </Divider>
      <ValidationsEditor
        fieldLevel
        rules={s['x-zeokeel-validations'] ?? []}
        onChange={(r) => edit((d) => setValidations(d, fieldPath(field), r))}
      />
      <Divider />
      <Popconfirm
        title={t('designer.field.confirmRemove')}
        onConfirm={() => {
          if (edit((d) => removeField(d, field))) onRemoved()
        }}
      >
        <Button danger>{t('designer.field.remove')}</Button>
      </Popconfirm>
    </div>
  )
}
