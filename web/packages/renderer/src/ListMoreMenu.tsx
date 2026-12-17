// 列表页头的 "更多"（ADR-140）：页头只保留一个主按钮 "新建<对象>"，导入、导出、最近删除收进一个次要按钮的菜单。
import { useTranslation } from '@zeokeel/i18n'
import { ZkDownIcon } from '@zeokeel/ui'
import { Button, Dropdown } from 'antd'

export type ListMoreKey = 'import' | 'export-xlsx' | 'export-csv' | 'recently-deleted'

/** 按能力列出菜单项（顺序固定：导入、导出为 Excel、导出为 CSV、最近删除）。 */
export function listMoreKeys(p: { canImport: boolean; canExport: boolean; canRecover: boolean }): ListMoreKey[] {
  return [
    ...(p.canImport ? (['import'] as const) : []),
    ...(p.canExport ? (['export-xlsx', 'export-csv'] as const) : []),
    ...(p.canRecover ? (['recently-deleted'] as const) : []),
  ]
}

const LABEL: Record<ListMoreKey, string> = {
  import: 'transfer.import',
  'export-xlsx': 'transfer.exportXlsx',
  'export-csv': 'transfer.exportCsv',
  'recently-deleted': 'recordOps.recentlyDeleted',
}

export function ListMoreMenu({
  keys,
  onSelect,
  busy = false,
}: {
  keys: readonly ListMoreKey[]
  onSelect: (key: ListMoreKey) => void
  /** 导出进行中：按钮显示加载状态。 */
  busy?: boolean
}) {
  const { t } = useTranslation()
  if (keys.length === 0) return null
  return (
    <Dropdown
      trigger={['click']}
      placement="bottomRight"
      menu={{
        items: keys.map((k) => ({ key: k, label: <span data-action={k}>{t(LABEL[k])}</span> })),
        onClick: ({ key }) => onSelect(key as ListMoreKey),
      }}
    >
      <Button data-action="list-more" loading={busy} icon={<ZkDownIcon />} iconPlacement="end">
        {t('runtime.table.more')}
      </Button>
    </Dropdown>
  )
}
