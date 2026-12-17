// 对话顶部 "等你处理" 提示条（第 21.3.3 节，ADR-425）：取代常驻右栏的 "需要你处理" 区块。
// 本对话有待回答 / 待确认 / 被阻塞的事项时出现一行 "有 N 件事等你处理 · 定位"，没有时不出现、不占位。

import { ExclamationCircleOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import './aishell.css'

export function AttentionBar({ count, onLocate }: { count: number; onLocate: () => void }) {
  const { t } = useTranslation()
  if (count <= 0) return null
  return (
    <div data-zk="assistant-attention" role="status" className="zk-ai-attention">
      <ExclamationCircleOutlined aria-hidden="true" className="zk-ai-attention-icon" />
      <span className="zk-ai-ellipsis">{t('assistantWorkbench.panel.attentionCount', { count })}</span>
      <button type="button" className="zk-ai-attention-jump" data-action="assistant-attention-jump" onClick={onLocate}>
        {count > 1 ? t('assistantWorkbench.panel.jumpNext') : t('assistantWorkbench.panel.jump')}
      </button>
    </div>
  )
}
