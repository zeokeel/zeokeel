import { useTranslation } from '@zeokeel/i18n'
import { cssVar, px, StatusTag, tokens } from '@zeokeel/ui'
import { Alert, Space, Tag, Typography } from 'antd'
import { parseSkillSpec } from '../platform-admin/skillLogic.ts'
import type { SkillDetail } from '../platform-admin/skillsAdmin.ts'

type TFunc = ReturnType<typeof useTranslation>['t']

/** 范围业务化：部门级带归属部门名；未知层级归「其他」，不展示原始枚举值。 */
function scopeText(
  t: TFunc,
  level: string,
  ownerDeptId: string | null | undefined,
  deptName: (id: string) => string,
): string {
  if (level === 'builtin') return t('meSkills.scope.builtin')
  if (level === 'org') return t('meSkills.scope.org')
  if (level === 'department') {
    return ownerDeptId ? t('meSkills.scopeDept', { name: deptName(ownerDeptId) }) : t('meSkills.scope.department')
  }
  return t('meSkills.scope.other')
}

/** Skill 会用到的应用：能力 ID 的第一段（排除平台内置能力），映射为应用名；未知应用不显示键名。 */
export function skillApps(capabilities: readonly string[], appName: (key: string) => string | undefined): string[] {
  const out: string[] = []
  for (const cap of capabilities) {
    const key = cap.split('.')[0] ?? ''
    if (!key || key === 'platform' || key === 'file' || key === 'browser') continue
    const name = appName(key)
    if (name && !out.includes(name)) out.push(name)
  }
  return out
}

function FieldLabel({ children }: { children: React.ReactNode }) {
  return (
    <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary'), marginBottom: tokens.space[1] }}>
      {children}
    </div>
  )
}

/**
 * Skill 详情（只读，ADR-208）：普通用户看业务说明（适用场景、会用到的应用、范围、状态）；
 * 管理员另有折叠的技术详情（内部名、版本、能力清单、参考资源、YAML 原文）。不执行其中任何脚本或提示词。
 */
export function SkillDetailView({
  detail,
  deptName = (id) => id,
  appName = () => undefined,
  technical = false,
}: {
  detail: SkillDetail
  deptName?: ((id: string) => string) | undefined
  appName?: ((key: string) => string | undefined) | undefined
  technical?: boolean
}) {
  const { t } = useTranslation()
  const parsed = parseSkillSpec(detail.spec)
  const title = detail.title || detail.name
  const apps = skillApps(parsed.capabilities, appName)
  return (
    <div data-zk="skill-detail" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
      <Space wrap size={tokens.space[2]}>
        <span
          style={{
            fontSize: tokens.font.size.md,
            fontWeight: tokens.font.weight.semibold,
            color: cssVar('color.text'),
          }}
        >
          {title}
        </span>
        <StatusTag tone={detail.enabled === false ? 'neutral' : 'success'}>
          {detail.enabled === false ? t('meSkills.disabled') : t('meSkills.enabled')}
        </StatusTag>
        <StatusTag tone="neutral" data-zk="skill-scope">
          {scopeText(t, detail.scopeLevel, detail.ownerDeptId, deptName)}
        </StatusTag>
      </Space>
      <div>
        <FieldLabel>{t('meSkills.when')}</FieldLabel>
        <Typography.Paragraph style={{ margin: 0 }}>{parsed.when || t('meSkills.whenFallback')}</Typography.Paragraph>
      </div>
      {apps.length > 0 && (
        <div data-zk="skill-apps">
          <FieldLabel>{t('meSkills.apps')}</FieldLabel>
          <Typography.Paragraph style={{ margin: 0 }}>{apps.join('、')}</Typography.Paragraph>
        </div>
      )}
      <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
        {t('meSkills.howItWorks')}
      </Typography.Text>
      {technical && (
        <details data-zk="skill-technical">
          <summary style={{ cursor: 'pointer', color: cssVar('color.textSecondary') }}>
            {t('meSkills.technical')}
          </summary>
          <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3], marginTop: tokens.space[3] }}>
            <Alert type="info" showIcon data-zk="skill-readonly-note" title={t('meSkills.readOnlyNote')} />
            <Space wrap size={tokens.space[2]}>
              <Tag>{detail.name}</Tag>
              <StatusTag tone="processing" data-zk="skill-version">
                {t('meSkills.version', { version: detail.version })}
              </StatusTag>
            </Space>
            <div>
              <FieldLabel>{t('meSkills.capabilities')}</FieldLabel>
              {parsed.capabilities.length > 0 ? (
                <Space wrap size={tokens.space[1]} data-zk="skill-capabilities">
                  {parsed.capabilities.map((cap) => (
                    <Tag key={cap} style={{ fontFamily: tokens.font.familyMono }}>
                      {cap}
                    </Tag>
                  ))}
                </Space>
              ) : (
                <Typography.Text type="secondary">{t('meSkills.capabilitiesEmpty')}</Typography.Text>
              )}
            </div>
            {parsed.resources.length > 0 && (
              <div>
                <FieldLabel>{t('meSkills.resources')}</FieldLabel>
                <Space wrap size={tokens.space[1]} data-zk="skill-resources">
                  {parsed.resources.map((r) => (
                    <Tag key={r}>{r}</Tag>
                  ))}
                </Space>
              </div>
            )}
            <div>
              <FieldLabel>{t('meSkills.spec')}</FieldLabel>
              <pre
                data-zk="skill-spec"
                style={{
                  margin: 0,
                  padding: tokens.space[3],
                  background: cssVar('color.bgLayout'),
                  borderRadius: tokens.radius.control,
                  border: `solid ${cssVar('color.border')}`,
                  borderWidth: 1,
                  fontFamily: tokens.font.familyMono,
                  fontSize: tokens.font.size.xs,
                  lineHeight: px(tokens.font.lineHeight.xs),
                  whiteSpace: 'pre-wrap',
                  overflowWrap: 'anywhere',
                  maxHeight: 480,
                  overflowY: 'auto',
                }}
              >
                {detail.spec}
              </pre>
            </div>
          </div>
        </details>
      )}
    </div>
  )
}
