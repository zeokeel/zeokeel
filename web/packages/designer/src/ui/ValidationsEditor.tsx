// CEL 校验规则（x-zeokeel-validations，第 5.5.5 节）。

import { DeleteOutlined, PlusOutlined } from '@ant-design/icons'
import { EmptyState } from '@zeokeel/ui'
import { Button, Card, Space } from 'antd'
import type { ValidationRule } from '../object.ts'
import { SelectField, SwitchField, TextField } from './controls.tsx'
import { useT } from './i18n.ts'

const REASONS = ['FieldValueInvalid', 'FieldValueRequired', 'FieldValueForbidden', 'FieldValueDuplicate']
const WHEN = ['always', 'create', 'update']

export function ValidationsEditor({
  rules,
  onChange,
  fieldLevel,
}: {
  rules: readonly ValidationRule[]
  onChange: (rules: ValidationRule[]) => void
  /** 字段级规则：self 为字段值，不提供 fieldPath。 */
  fieldLevel?: boolean
}) {
  const t = useT()
  const patch = (i: number, p: Partial<ValidationRule>) =>
    onChange(rules.map((r, j) => (j === i ? ({ ...r, ...p } as ValidationRule) : r)))
  return (
    <Space orientation="vertical" style={{ width: '100%' }} data-testid="validations">
      {rules.length === 0 && <EmptyState size="inline" illustration="list" title={t('designer.validation.empty')} />}
      {rules.map((r, i) => (
        <Card
          // biome-ignore lint/suspicious/noArrayIndexKey: 规则没有稳定标识，按位置编辑
          key={i}
          size="small"
          title={`${t('designer.validation.rule')} ${i + 1}`}
          extra={
            <Button
              size="small"
              icon={<DeleteOutlined />}
              aria-label={t('designer.common.delete')}
              onClick={() => onChange(rules.filter((_, j) => j !== i))}
            />
          }
        >
          <TextField
            label={t('designer.validation.expr')}
            code
            multiline
            value={r.rule}
            onCommit={(v) => patch(i, { rule: v })}
            help={fieldLevel ? t('designer.validation.fieldHelp') : t('designer.validation.objectHelp')}
          />
          <TextField
            label={t('designer.validation.message')}
            value={r.message}
            onCommit={(v) => patch(i, { message: v })}
          />
          <TextField
            label={t('designer.validation.messageExpression')}
            code
            value={r.messageExpression}
            onCommit={(v) => patch(i, { messageExpression: v || undefined })}
          />
          <Space wrap>
            <SelectField
              label={t('designer.validation.reason')}
              value={r.reason}
              allowClear
              options={REASONS.map((x) => ({ value: x, label: x }))}
              onCommit={(v) => patch(i, { reason: v as ValidationRule['reason'] })}
            />
            <SelectField
              label={t('designer.validation.when')}
              value={r.when}
              allowClear
              options={WHEN.map((x) => ({ value: x, label: t(`designer.validation.whens.${x}`) }))}
              onCommit={(v) => patch(i, { when: v as ValidationRule['when'] })}
            />
            {!fieldLevel && (
              <TextField
                label={t('designer.validation.fieldPath')}
                code
                placeholder=".field"
                value={r.fieldPath}
                onCommit={(v) => patch(i, { fieldPath: v || undefined })}
              />
            )}
            <SwitchField
              label={t('designer.validation.optionalOldSelf')}
              value={r.optionalOldSelf}
              onCommit={(v) => patch(i, { optionalOldSelf: v || undefined })}
            />
          </Space>
        </Card>
      ))}
      <Button icon={<PlusOutlined />} onClick={() => onChange([...rules, { rule: '', message: '' }])}>
        {t('designer.validation.add')}
      </Button>
    </Space>
  )
}
