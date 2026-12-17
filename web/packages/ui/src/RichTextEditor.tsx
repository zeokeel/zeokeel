import { useTranslation } from '@zeokeel/i18n'
import { Button, Space } from 'antd'
import { useMemo, useRef } from 'react'
import { sanitizeHtml } from './sanitize.ts'
import { cssVar, tokens } from './theme/index.ts'

export interface RichTextEditorProps {
  value: string | undefined
  onChange?: (html: string) => void
  disabled?: boolean
  id?: string
  'aria-label'?: string
}

type Command =
  | 'bold'
  | 'italic'
  | 'underline'
  | 'insertUnorderedList'
  | 'insertOrderedList'
  | 'createLink'
  | 'removeFormat'

const TOOLS: ReadonlyArray<{ cmd: Command; key: string; text: string }> = [
  { cmd: 'bold', key: 'ui.bold', text: 'B' },
  { cmd: 'italic', key: 'ui.italic', text: 'I' },
  { cmd: 'underline', key: 'ui.underline', text: 'U' },
  { cmd: 'insertUnorderedList', key: 'ui.bulletList', text: '•' },
  { cmd: 'insertOrderedList', key: 'ui.orderedList', text: '1.' },
  { cmd: 'createLink', key: 'ui.link', text: '🔗' },
  { cmd: 'removeFormat', key: 'ui.clear', text: '⌫' },
]

/**
 * 富文本编辑器：contentEditable + 工具栏。载入的 HTML 先经白名单清洗；提交的 HTML 由服务端权威清洗（第 5.5.4 节）。
 * 内容只在挂载时写入（非受控），避免输入时光标跳动。
 */
export function RichTextEditor({ value, onChange, disabled, id, 'aria-label': ariaLabel }: RichTextEditorProps) {
  const { t } = useTranslation()
  const ref = useRef<HTMLDivElement>(null)
  // biome-ignore lint/correctness/useExhaustiveDependencies: 只在挂载时载入初始内容
  const initial = useMemo(() => ({ __html: sanitizeHtml(value ?? '') }), [])

  const emit = () => {
    if (ref.current) onChange?.(sanitizeHtml(ref.current.innerHTML))
  }
  const exec = (cmd: Command) => {
    ref.current?.focus()
    if (cmd === 'createLink') {
      const url = window.prompt(t('ui.linkPrompt'))
      if (!url || !/^(https?:|mailto:)/i.test(url.trim())) return
      document.execCommand(cmd, false, url.trim())
    } else {
      document.execCommand(cmd)
    }
    emit()
  }

  return (
    <div
      className="zeokeel-richtext"
      style={{
        borderWidth: 1,
        borderStyle: 'solid',
        borderColor: cssVar('color.border'),
        borderRadius: tokens.radius.control,
      }}
    >
      {!disabled && (
        <Space
          size={2}
          style={{
            padding: tokens.space[1],
            borderBottomWidth: 1,
            borderBottomStyle: 'solid',
            borderBottomColor: cssVar('color.split'),
          }}
          role="toolbar"
        >
          {TOOLS.map((tool) => (
            <Button
              key={tool.cmd}
              size="small"
              type="text"
              aria-label={t(tool.key)}
              title={t(tool.key)}
              onMouseDown={(e) => e.preventDefault()}
              onClick={() => exec(tool.cmd)}
            >
              {tool.text}
            </Button>
          ))}
        </Space>
      )}
      {/* biome-ignore lint/a11y/useSemanticElements: 富文本需要 contentEditable，textarea 无法承载格式 */}
      <div
        id={id}
        ref={ref}
        tabIndex={0}
        role="textbox"
        aria-multiline="true"
        aria-label={ariaLabel}
        aria-readonly={disabled ? 'true' : undefined}
        contentEditable={!disabled}
        suppressContentEditableWarning
        style={{ minHeight: 120, paddingBlock: tokens.space[1], paddingInline: 11, outline: 'none' }}
        onInput={emit}
        onBlur={emit}
        // biome-ignore lint/security/noDangerouslySetInnerHtml: 内容已经过 sanitizeHtml 白名单清洗
        dangerouslySetInnerHTML={initial}
      />
    </div>
  )
}
