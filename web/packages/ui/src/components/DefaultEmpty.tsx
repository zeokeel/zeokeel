import { useTranslation } from '@zeokeel/i18n'
import { EmptyState } from './EmptyState.tsx'

/** 选择类组件的空列表是 "没有可选项"，其余（表格、列表等）是 "暂无数据"。 */
const PICKERS: ReadonlySet<string> = new Set([
  'Select',
  'Cascader',
  'TreeSelect',
  'Transfer',
  'Mentions',
  'AutoComplete',
])

/** ConfigProvider.renderEmpty 的实现：区块级空状态（ADR-131）。页面应尽量给出写明原因与去处的 EmptyState。 */
export function DefaultEmpty({ componentName }: { componentName?: string | undefined }) {
  const { t } = useTranslation()
  const picker = componentName !== undefined && PICKERS.has(componentName)
  return (
    <EmptyState
      size="inline"
      illustration={picker ? 'search' : 'list'}
      title={t(picker ? 'zk.empty.noOptions' : 'zk.empty.noData')}
    />
  )
}
