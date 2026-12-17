import { RobotOutlined } from '@ant-design/icons'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, tint, tokens } from '@zeokeel/ui'

/** useTranslation() 的 t。 */
type TFunc = ReturnType<typeof useTranslation>['t']

const OBJECT_EXAMPLES = ['field', 'status', 'approval', 'report'] as const
const BLANK_EXAMPLES = ['crm', 'leave', 'asset', 'ticket'] as const

/**
 * buildExamples：AI 构建页的 4 条示例提问（ADR-134）。按应用当前的对象生成（第一个对象用于字段与状态，
 * 第二个对象——没有时仍是第一个——用于审批与报表）；空白应用给出 "描述业务" 的示例。
 */
export function buildExamples(t: TFunc, objects: readonly string[]): string[] {
  const [first, second = first] = objects
  if (first === undefined) return BLANK_EXAMPLES.map((k) => t(`states.build.blankExamples.${k}`))
  return OBJECT_EXAMPLES.map((k) =>
    t(`states.build.examples.${k}`, { object: k === 'field' || k === 'status' ? first : second }),
  )
}

export interface BuildEmptyProps {
  /** 草稿中对象的显示名（按定义顺序）。 */
  objects: readonly string[]
  /** 点击示例：填入输入框（可以再改），不直接发送。 */
  onPick: (text: string) => void
}

/** AI 构建页的空对话：能力说明 + 示例提问 + "草稿与本人确认" 的说明（ADR-134）。 */
export function BuildEmpty({ objects, onPick }: BuildEmptyProps) {
  const { t } = useTranslation()
  const examples = buildExamples(t, objects)
  return (
    <section
      data-zk="build-empty"
      aria-labelledby="build-empty-title"
      style={{ maxWidth: 560, marginInline: 'auto', paddingBlock: tokens.space[8], textAlign: 'center' }}
    >
      <span
        aria-hidden="true"
        style={{
          display: 'inline-grid',
          placeItems: 'center',
          width: 48,
          height: 48,
          borderRadius: '50%',
          fontSize: tokens.font.size.xl,
          color: cssVar('color.primary'),
          background: tint(cssVar('color.primary'), 10),
        }}
      >
        <RobotOutlined />
      </span>
      <h2
        id="build-empty-title"
        style={{
          margin: `${tokens.space[4]}px 0 ${tokens.space[2]}px`,
          fontSize: tokens.font.size.md,
          lineHeight: `${tokens.font.lineHeight.md}px`,
          fontWeight: tokens.font.weight.semibold,
          color: cssVar('color.text'),
        }}
      >
        {t('states.build.title')}
      </h2>
      <p style={{ margin: 0, color: cssVar('color.textSecondary'), textWrap: 'pretty' }}>
        {t(objects.length > 0 ? 'states.build.desc' : 'states.build.descBlank')}
      </p>
      <div
        style={{
          marginTop: tokens.space[6],
          marginBottom: tokens.space[2],
          fontSize: tokens.font.size.xs,
          color: cssVar('color.textTertiary'),
        }}
      >
        {t('states.build.examplesTitle')}
      </div>
      <div style={{ display: 'flex', flexWrap: 'wrap', gap: tokens.space[2], justifyContent: 'center' }}>
        {examples.map((text) => (
          <button key={text} type="button" className="zk-chip" onClick={() => onPick(text)}>
            {text}
          </button>
        ))}
      </div>
      <p
        style={{
          margin: `${tokens.space[6]}px 0 0`,
          fontSize: tokens.font.size.xs,
          color: cssVar('color.textTertiary'),
        }}
      >
        {t('states.build.note')}
      </p>
    </section>
  )
}
