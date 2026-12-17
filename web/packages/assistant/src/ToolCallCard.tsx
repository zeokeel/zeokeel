import { type AssistantPart, errorFromResponse } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { errorText, StatusTag, type StatusTone } from '@zeokeel/ui'
import { Alert, Button, Collapse, Space, Typography } from 'antd'

type ToolPart = Extract<AssistantPart, { type: 'tool_call' }>

const json = (v: unknown) => {
  try {
    return JSON.stringify(v, null, 2) ?? ''
  } catch {
    return String(v)
  }
}

/** 结果中的业务摘要（例如 dsl_draft_plan 的 summary，ADR-040）。 */
function summaryOf(result: unknown): string | undefined {
  if (!result || typeof result !== 'object') return undefined
  const v = (result as { summary?: unknown }).summary
  return typeof v === 'string' && v ? v : undefined
}

/** 对象的查询与统计（<obj>.query / <obj>.aggregate，数据问答第 14.10 节）的显示名键；其他工具返回 undefined。 */
function dataToolKey(tool: string): string | undefined {
  if (/^[a-z][a-z0-9_]*[._]query$/.test(tool)) return 'assistant.tool.dataQuery'
  if (/^[a-z][a-z0-9_]*[._]aggregate$/.test(tool)) return 'assistant.tool.dataAggregate'
  return undefined
}

export interface ToolCallCardProps {
  part: ToolPart
  /** 打开确认对话框（需要人工确认的调用由用户在同一浏览器会话中确认，第 10.6.2 节第 1 条）。 */
  onConfirm?: () => void
}

/**
 * 助手的一次工具调用：业务语言的名称、状态、结果摘要；内部工具名、参数与原始结果在折叠的技术详情中（ADR-040）。
 */
export function ToolCallCard({ part, onConfirm }: ToolCallCardProps) {
  const { t } = useTranslation()
  const name = t(`assistant.tool.names.${part.tool.replaceAll('.', '_')}`, {
    defaultValue: t(dataToolKey(part.tool) ?? 'assistant.tool.generic'),
  })
  const summary = part.ok ? summaryOf(part.result) : undefined
  const needConfirm = part.confirmation !== undefined
  const state: { tone: StatusTone; label: string } = needConfirm
    ? { tone: 'warning', label: t('assistant.tool.needConfirm') }
    : part.ok === undefined && !part.error
      ? { tone: 'processing', label: t('assistant.tool.running') }
      : part.ok
        ? { tone: 'success', label: t('assistant.tool.ok') }
        : { tone: 'error', label: t('assistant.tool.failed') }

  return (
    <div data-part="tool" style={{ margin: '4px 0' }}>
      <Collapse
        size="small"
        items={[
          {
            key: part.id,
            label: (
              <Space>
                <Typography.Text>{name}</Typography.Text>
                <StatusTag tone={state.tone}>{state.label}</StatusTag>
              </Space>
            ),
            children: (
              <Space orientation="vertical" style={{ width: '100%' }}>
                <Typography.Text type="secondary">
                  {t('assistant.tool.details')} · <Typography.Text code>{part.tool}</Typography.Text>
                </Typography.Text>
                <Typography.Text type="secondary">{t('assistant.tool.args')}</Typography.Text>
                <pre style={{ margin: 0, maxHeight: 200, overflow: 'auto', fontSize: 12 }}>{json(part.args)}</pre>
                {part.ok && part.result !== undefined && (
                  <>
                    <Typography.Text type="secondary">{t('assistant.tool.result')}</Typography.Text>
                    <pre style={{ margin: 0, maxHeight: 200, overflow: 'auto', fontSize: 12 }}>{json(part.result)}</pre>
                  </>
                )}
              </Space>
            ),
          },
        ]}
      />
      {summary && (
        <Typography.Paragraph type="secondary" style={{ margin: '4px 0 0', fontSize: 12 }}>
          {summary}
        </Typography.Paragraph>
      )}
      {part.error && !needConfirm && (
        <Alert type="error" showIcon title={errorText(t, errorFromResponse(0, part.error))} style={{ marginTop: 4 }} />
      )}
      {needConfirm && onConfirm && (
        <Button type="primary" size="small" data-action="confirm" style={{ marginTop: 4 }} onClick={onConfirm}>
          {t('assistant.tool.goConfirm')}
        </Button>
      )}
    </div>
  )
}
