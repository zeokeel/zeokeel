import { useTranslation } from '@zeokeel/i18n'
import { Select, Spin } from 'antd'
import { useEffect, useMemo, useRef, useState } from 'react'
import { debounce, mergeOptions, type Option } from './options.ts'
import { type EntityKind, type RecordTarget, usePickerSource } from './source.tsx'

export interface EntitySelectProps {
  kind: EntityKind
  target?: RecordTarget
  value: string | string[] | undefined
  onChange?: (v: string | string[] | undefined) => void
  multiple?: boolean
  disabled?: boolean
  /** 已选值的显示名（例如 get 的 expand 结果）。 */
  initialOptions?: readonly Option[]
  placeholder?: string
  id?: string
  'aria-label'?: string
  status?: 'error'
}

const EMPTY: readonly Option[] = []

/** 人员、部门、记录选择：带搜索（调用注入的 PickerSource），已选值显示名称而不是 ID。 */
export function EntitySelect({
  kind,
  target,
  value,
  onChange,
  multiple,
  disabled,
  initialOptions = EMPTY,
  placeholder,
  id,
  status,
  'aria-label': ariaLabel,
}: EntitySelectProps) {
  const { t } = useTranslation()
  const source = usePickerSource()
  const [options, setOptions] = useState<Option[]>(() => [...initialOptions])
  const [loading, setLoading] = useState(false)
  const abort = useRef<AbortController | null>(null)

  const selected = useMemo(() => (value === undefined ? [] : Array.isArray(value) ? value : [value]), [value])

  // 解析没有显示名的已选值（不带级联条件：已选值即使不再匹配也要显示名称）
  const plain = useMemo(
    () => (target ? { object: target.object, ...(target.app ? { app: target.app } : {}) } : undefined),
    [target],
  )
  useEffect(() => {
    const known = new Set(options.map((o) => o.value))
    const missing = selected.filter((v) => !known.has(v))
    if (missing.length === 0) return
    const ac = new AbortController()
    source
      .resolve(kind, missing, plain, ac.signal)
      .then((r) => setOptions((o) => mergeOptions(o, r)))
      .catch(() => {})
    return () => ac.abort()
  }, [selected, options, source, kind, plain])

  const search = useMemo(
    () =>
      debounce((q: string) => {
        abort.current?.abort()
        const ac = new AbortController()
        abort.current = ac
        setLoading(true)
        source
          .search(kind, q, target, ac.signal)
          .then((r) =>
            setOptions((o) =>
              mergeOptions(
                o.filter((x) => selected.includes(x.value)),
                r,
              ),
            ),
          )
          .catch(() => {})
          .finally(() => {
            if (abort.current === ac) setLoading(false)
          })
      }, 300),
    [source, kind, target, selected],
  )
  useEffect(() => () => search.cancel(), [search])

  return (
    <Select
      id={id}
      aria-label={ariaLabel}
      style={{ width: '100%' }}
      mode={multiple ? 'multiple' : undefined}
      allowClear
      showSearch={{ filterOption: false, onSearch: search }}
      disabled={disabled}
      status={status}
      placeholder={placeholder ?? t('ui.search')}
      value={multiple ? selected : selected[0]}
      options={options}
      notFoundContent={loading ? <Spin size="small" /> : undefined}
      onOpenChange={(open) => {
        if (open) search('')
      }}
      onChange={(v: string | string[] | undefined) => onChange?.(v === undefined || v === null ? undefined : v)}
    />
  )
}
