// 设计器的通用输入控件：输入在失焦或回车时提交（避免逐字改写 YAML，例如逐字改名）。

import { errorText } from '@zeokeel/ui'
import { Form, Input, InputNumber, Select, Switch, Typography } from 'antd'
import { type ReactNode, useState } from 'react'
import { parse as parseYaml, stringify as stringifyYaml } from 'yaml'
import { useT } from './i18n.ts'

interface Base {
  label?: ReactNode
  help?: ReactNode
  /** 校验错误（来自 draft.validate 的诊断或即时检查）。 */
  error?: string | undefined
}

function Item({ label, help, error, children }: Base & { children: ReactNode }) {
  return (
    <Form.Item
      label={label}
      help={error ?? help}
      validateStatus={error ? 'error' : undefined}
      style={{ marginBottom: 12 }}
    >
      {children}
    </Form.Item>
  )
}

export function TextField({
  value,
  onCommit,
  placeholder,
  code,
  multiline,
  disabled,
  ...base
}: Base & {
  value: string | undefined
  onCommit: (v: string) => void
  placeholder?: string
  /** 等宽字体（CEL 表达式、能力 ID）。 */
  code?: boolean
  multiline?: boolean
  disabled?: boolean
}) {
  const [draft, setDraft] = useState<string | undefined>(undefined)
  const shown = draft ?? value ?? ''
  const commit = () => {
    if (draft !== undefined && draft !== (value ?? '')) onCommit(draft)
    setDraft(undefined)
  }
  const style = code ? { fontFamily: 'monospace' } : undefined
  return (
    <Item {...base}>
      {multiline ? (
        <Input.TextArea
          value={shown}
          style={style}
          autoSize={{ minRows: 2, maxRows: 8 }}
          placeholder={placeholder}
          disabled={disabled}
          aria-label={typeof base.label === 'string' ? base.label : undefined}
          onChange={(e) => setDraft(e.target.value)}
          onBlur={commit}
        />
      ) : (
        <Input
          value={shown}
          style={style}
          placeholder={placeholder}
          disabled={disabled}
          aria-label={typeof base.label === 'string' ? base.label : undefined}
          onChange={(e) => setDraft(e.target.value)}
          onBlur={commit}
          onPressEnter={commit}
        />
      )}
    </Item>
  )
}

export function NumberField({
  value,
  onCommit,
  min,
  max,
  ...base
}: Base & { value: number | undefined; onCommit: (v: number | undefined) => void; min?: number; max?: number }) {
  return (
    <Item {...base}>
      <InputNumber
        value={value ?? null}
        min={min}
        max={max}
        style={{ width: '100%' }}
        aria-label={typeof base.label === 'string' ? base.label : undefined}
        onChange={(v) => onCommit(v === null ? undefined : Number(v))}
      />
    </Item>
  )
}

export interface Option {
  value: string
  label: ReactNode
}

export function SelectField({
  value,
  options,
  onCommit,
  allowClear,
  placeholder,
  ...base
}: Base & {
  value: string | undefined
  options: readonly Option[]
  onCommit: (v: string | undefined) => void
  allowClear?: boolean
  placeholder?: string
}) {
  return (
    <Item {...base}>
      <Select
        value={value}
        options={options as Option[]}
        allowClear={allowClear}
        placeholder={placeholder}
        showSearch={{ optionFilterProp: ['label', 'value'] }}
        aria-label={typeof base.label === 'string' ? base.label : undefined}
        onChange={(v) => onCommit(v ?? undefined)}
        style={{ width: '100%' }}
      />
    </Item>
  )
}

/** 多值：options 给出时只能从中选择（顺序即值的顺序），否则可自由输入（tags）。 */
export function ListField({
  value,
  options,
  onCommit,
  placeholder,
  ...base
}: Base & {
  value: readonly string[] | undefined
  options?: readonly Option[]
  onCommit: (v: string[]) => void
  placeholder?: string
}) {
  return (
    <Item {...base}>
      <Select
        mode={options ? 'multiple' : 'tags'}
        value={[...(value ?? [])]}
        options={options as Option[] | undefined}
        placeholder={placeholder}
        aria-label={typeof base.label === 'string' ? base.label : undefined}
        onChange={(v: string[]) => onCommit(v)}
        style={{ width: '100%' }}
      />
    </Item>
  )
}

export function SwitchField({
  value,
  onCommit,
  ...base
}: Base & { value: boolean | undefined; onCommit: (v: boolean) => void }) {
  return (
    <Item {...base}>
      <Switch
        checked={value === true}
        onChange={onCommit}
        aria-label={typeof base.label === 'string' ? base.label : undefined}
      />
    </Item>
  )
}

/** YAML 片段：结构复杂、设计器没有专门控件的部分（过滤条件、聚合参数、事件数据等）。失焦时解析并提交。 */
export function YamlField({ value, onCommit, ...base }: Base & { value: unknown; onCommit: (v: unknown) => void }) {
  const t = useT()
  const text = value === undefined ? '' : stringifyYaml(value, { lineWidth: 0, flowCollectionPadding: false })
  const [draft, setDraft] = useState<string | undefined>(undefined)
  const [err, setErr] = useState<string>()
  const commit = () => {
    if (draft === undefined || draft === text) return setDraft(undefined)
    try {
      const v = draft.trim() === '' ? undefined : (parseYaml(draft) as unknown)
      setErr(undefined)
      setDraft(undefined)
      onCommit(v)
    } catch (e) {
      setErr(`${t('designer.common.invalidYaml')}: ${errorText(t, e)}`)
    }
  }
  return (
    <Item {...base} error={err ?? base.error}>
      <Input.TextArea
        value={draft ?? text}
        style={{ fontFamily: 'monospace' }}
        autoSize={{ minRows: 2, maxRows: 14 }}
        aria-label={typeof base.label === 'string' ? base.label : undefined}
        onChange={(e) => setDraft(e.target.value)}
        onBlur={commit}
      />
    </Item>
  )
}

export function Hint({ children }: { children: ReactNode }) {
  return (
    <Typography.Paragraph type="secondary" style={{ fontSize: 12 }}>
      {children}
    </Typography.Paragraph>
  )
}
