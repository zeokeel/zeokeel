import { useTranslation } from '@zeokeel/i18n'
import type { FieldMeta } from '@zeokeel/renderer'
import { Button, Popup, Selector } from 'antd-mobile'
import { useState } from 'react'

export interface FilterPanelProps {
  visible: boolean
  fields: readonly FieldMeta[]
  value: Record<string, unknown>
  onClose: () => void
  onApply: (v: Record<string, unknown>) => void
}

/** 筛选面板：枚举与多选为多选标签（属于 / 包含任一），布尔为是 / 否（条件同桌面端快捷筛选）。 */
export function FilterPanel({ visible, fields, value, onClose, onApply }: FilterPanelProps) {
  const { t } = useTranslation()
  const [draft, setDraft] = useState(value)
  const set = (name: string, v: unknown) =>
    setDraft((d) => {
      const n = { ...d }
      if (v === undefined || (Array.isArray(v) && v.length === 0)) delete n[name]
      else n[name] = v
      return n
    })
  return (
    <Popup visible={visible} onMaskClick={onClose} afterShow={() => setDraft(value)} bodyStyle={{ maxHeight: '80vh' }}>
      <div className="m-filter">
        {fields.map((f) => (
          <div key={f.name} className="m-filter-field">
            <div className="m-filter-title">{f.title}</div>
            {f.type === 'boolean' ? (
              <Selector
                options={[
                  { label: t('common.yes'), value: 'true' },
                  { label: t('common.no'), value: 'false' },
                ]}
                value={draft[f.name] === undefined ? [] : [String(draft[f.name])]}
                onChange={(v) => set(f.name, v[0] === undefined ? undefined : v[0] === 'true')}
              />
            ) : (
              <Selector
                multiple
                options={f.options.map((o) => ({ label: o.title, value: o.value }))}
                value={Array.isArray(draft[f.name]) ? (draft[f.name] as string[]) : []}
                onChange={(v) => set(f.name, v)}
              />
            )}
          </div>
        ))}
        <div className="m-filter-actions">
          <Button block onClick={() => setDraft({})}>
            {t('mobile.filterReset')}
          </Button>
          <Button
            block
            color="primary"
            onClick={() => {
              onApply(draft)
              onClose()
            }}
          >
            {t('mobile.filterApply')}
          </Button>
        </div>
      </div>
    </Popup>
  )
}
