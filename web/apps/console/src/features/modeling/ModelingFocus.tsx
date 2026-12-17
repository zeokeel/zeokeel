import { HistoryOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { Button } from 'antd'
import { useNavigate, useParams } from 'react-router'
import { useCapabilities } from '../useNav.ts'
import { ModelingPage } from './ModelingPage.tsx'

/** 流程页工具栏中的 "运行记录" 入口（ADR-124），有 <app>.flow.list 时显示。 */
function RunsLink() {
  const { t } = useTranslation()
  const { app = '' } = useParams()
  const navigate = useNavigate()
  const caps = useCapabilities(app)
  if (!caps?.has(`${app}.flow.list`)) return null
  return (
    <Button
      icon={<HistoryOutlined />}
      data-action="flow-runs"
      onClick={() => navigate(`/studio/${encodeURIComponent(app)}/runs`)}
    >
      {t('flowRuns.nav')}
    </Button>
  )
}

/** /studio/:app/model、/model/:object：数据模型（对象关系图与对象、字段）。 */
export function ModelPage() {
  return <ModelingPage focus="model" />
}

/** /studio/:app/flows、/flows/:name：流程与审批。 */
export function FlowsPage() {
  return <ModelingPage focus="flows" extra={<RunsLink />} />
}

/** /studio/:app/pages：页面与导航（视图、表单、导航菜单）。 */
export function PagesPage() {
  return <ModelingPage focus="pages" />
}
