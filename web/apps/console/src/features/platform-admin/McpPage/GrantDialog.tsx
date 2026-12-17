import type { AppItem, FederationServer } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, FormField, StatusTag, tokens } from '@zeokeel/ui'
import { Checkbox, Collapse, Modal, Radio, Select, Space, Tag, Typography } from 'antd'
import { useEffect, useId, useState } from 'react'
import { SubjectPicker, type SubjectType } from '../../../shared/pickers.tsx'
import { idem, useAction } from '../../../shared/useAction.ts'
import {
  ALL_TARGET,
  GRANT_TEMPLATES,
  type GrantDraft,
  type GrantField,
  type GrantInputError,
  type GrantTemplate,
  grantFormState,
  grantSetInput,
  type McpGrantItem,
  type McpRole,
  saveGrant,
  targetChoices,
  targetInfo,
} from '../mcpGrant.ts'
import { subjectNameOf, subjectTypeLabel, TargetControl, targetText } from './parts.tsx'

// ---------- 一键授权（模板 + 高级 tool_filter） ----------

function GrantDialog({
  open,
  editing,
  role,
  apps,
  servers,
  knownExtPrefixes,
  manualExt,
  appsLoading,
  serversLoading,
  defaultTarget,
  onClose,
  onSaved,
}: {
  open: boolean
  editing: McpGrantItem | null
  role: McpRole
  apps: readonly Pick<AppItem, 'key' | 'name' | 'status'>[]
  servers: readonly Pick<FederationServer, 'prefix' | 'title'>[]
  knownExtPrefixes: readonly string[]
  manualExt: boolean
  appsLoading: boolean
  serversLoading: boolean
  defaultTarget?: string | undefined
  onClose: () => void
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { busy, run, message } = useAction()
  const [subject, setSubject] = useState<{ subjectType: SubjectType; subjectId?: string | undefined }>({
    subjectType: 'user',
  })
  const [target, setTarget] = useState<string | undefined>(undefined)
  const [manualPrefix, setManualPrefix] = useState('')
  const [template, setTemplate] = useState<GrantTemplate>('readonly')
  const [includeSub, setIncludeSub] = useState(false)
  const [allowEnabled, setAllowEnabled] = useState(false)
  const [allow, setAllow] = useState<string[]>([])
  const [deny, setDeny] = useState<string[]>([])
  const [errors, setErrors] = useState<Partial<Record<GrantField, GrantInputError>>>({})
  const targetId = useId()
  const prefixId = useId()
  const allowId = useId()
  const denyId = useId()

  // 每次打开按编辑对象（或新建默认值）重置表单；关闭后不保留上一次的输入
  // biome-ignore lint/correctness/useExhaustiveDependencies: 仅在打开或切换编辑对象时重置
  useEffect(() => {
    if (!open) return
    const s = grantFormState(editing, { target: defaultTarget })
    setSubject({ subjectType: s.subjectType, subjectId: s.subjectId })
    setTarget(s.target)
    setManualPrefix(s.manualPrefix)
    setTemplate(s.template)
    setIncludeSub(s.includeSubDepartments)
    setAllowEnabled(s.allowEnabled)
    setAllow(s.allow)
    setDeny(s.deny)
    setErrors({})
  }, [open, editing])

  const clearError = (...fields: GrantField[]) =>
    setErrors((prev) => {
      if (!fields.some((f) => f in prev)) return prev
      const next = { ...prev }
      for (const f of fields) delete next[f]
      return next
    })

  const errorTextFor = (field: GrantField): string | undefined => {
    const e = errors[field]
    if (!e) return undefined
    switch (field) {
      case 'subject':
        return t('mcp.err.subject')
      case 'target':
        return t('mcp.err.target')
      case 'manualPrefix':
        return t('mcp.err.prefix')
      case 'template':
        return t('mcp.err.template')
      case 'allow':
      case 'deny':
        return t('mcp.err.tool', { names: (e.invalid ?? []).join('、') })
    }
  }

  const subjectType = editing ? editing.subjectType : subject.subjectType
  const choices = targetChoices({ role, apps, servers, knownExtPrefixes, allowAll: true, manualExt })
  const draft: GrantDraft = editing
    ? {
        subjectType: editing.subjectType,
        subjectId: editing.subjectId,
        target: editing.app ?? ALL_TARGET,
        manualPrefix: '',
        template,
        includeSubDepartments: includeSub,
        allowEnabled,
        allow,
        deny,
      }
    : {
        subjectType: subject.subjectType,
        subjectId: subject.subjectId,
        target,
        manualPrefix,
        template,
        includeSubDepartments: includeSub,
        allowEnabled,
        allow,
        deny,
      }

  const submit = async () => {
    const built = grantSetInput(draft)
    if (!built.ok) {
      const next: Partial<Record<GrantField, GrantInputError>> = {}
      for (const e of built.errors) if (!next[e.field]) next[e.field] = e
      setErrors(next)
      return
    }
    const ok = await run(async () => {
      await saveGrant(client, draft, idem())
    })
    if (!ok) return
    void message.success(t('mcp.saved'))
    onSaved()
    onClose()
  }

  const targetHint =
    target === ALL_TARGET
      ? t('mcp.allTargetHint')
      : role === 'ext'
        ? t('mcp.targetExtOnlyHint')
        : manualExt
          ? t('mcp.targetManualHint')
          : undefined

  return (
    <Modal
      open={open}
      title={editing ? t('mcp.editTitle') : t('mcp.add')}
      width={640}
      onCancel={onClose}
      onOk={() => void submit()}
      okText={t('mcp.save')}
      cancelText={t('common.cancel')}
      confirmLoading={busy}
      destroyOnHidden
      maskClosable={false}
    >
      <div data-zk="grant-dialog">
        <Space orientation="vertical" size={tokens.space[4]} style={{ width: '100%' }}>
          {editing ? (
            <div
              data-zk="grant-fixed"
              style={{
                display: 'flex',
                flexDirection: 'column',
                gap: tokens.space[2],
                padding: tokens.space[3],
                borderRadius: tokens.radius.control,
                background: cssVar('color.bgLayout'),
                border: `solid ${cssVar('color.border')}`,
                borderWidth: 1,
              }}
            >
              <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: tokens.space[2] }}>
                <span style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
                  {t('mcp.subject')}
                </span>
                <Tag>{subjectTypeLabel(t, editing.subjectType)}</Tag>
                <span style={{ color: cssVar('color.text') }}>{subjectNameOf(t, editing)}</span>
                {editing.subjectType === 'department' && editing.includeSubDepartments && (
                  <StatusTag tone="accent">{t('mcp.includeSubTag')}</StatusTag>
                )}
              </div>
              <div style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: tokens.space[2] }}>
                <span style={{ color: cssVar('color.textSecondary'), fontSize: tokens.font.size.xs }}>
                  {t('mcp.target')}
                </span>
                <span style={{ color: cssVar('color.text') }}>
                  {targetText(targetInfo(editing.app, apps, servers), t)}
                </span>
              </div>
              {editing.app === null && (
                <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
                  {t('mcp.allTargetHint')}
                </Typography.Text>
              )}
              <Typography.Text type="secondary" style={{ fontSize: tokens.font.size.xs }}>
                {t('mcp.editFixedHint')}
              </Typography.Text>
            </div>
          ) : (
            <>
              <FormField
                label={t('mcp.subject')}
                required
                error={errorTextFor('subject')}
                hint={role === 'ext' ? t('mcp.orgSubjectHint') : undefined}
              >
                <SubjectPicker
                  types={['user', 'group', 'department']}
                  value={subject}
                  onChange={(v) => {
                    setSubject(v)
                    clearError('subject')
                  }}
                />
              </FormField>
              <FormField
                label={t('mcp.target')}
                required
                error={errorTextFor('target') ?? errorTextFor('manualPrefix')}
                hint={targetHint}
                htmlFor={targetId}
              >
                <TargetControl
                  id={targetId}
                  prefixId={prefixId}
                  value={target}
                  onChange={(v) => {
                    setTarget(v)
                    clearError('target', 'manualPrefix')
                  }}
                  manualPrefix={manualPrefix}
                  onManualPrefixChange={(v) => {
                    setManualPrefix(v)
                    clearError('manualPrefix')
                  }}
                  choices={choices}
                  apps={apps}
                  servers={servers}
                  placeholder={role === 'all' ? t('mcp.targetPlaceholder') : t('mcp.extTargetPlaceholder')}
                  loading={appsLoading || serversLoading}
                />
              </FormField>
            </>
          )}

          <FormField
            label={t('mcp.template')}
            required
            error={errorTextFor('template')}
            hint={t(`mcp.templateDesc.${template}`)}
          >
            <Radio.Group
              aria-label={t('mcp.template')}
              value={template}
              onChange={(e) => {
                setTemplate(e.target.value as GrantTemplate)
                clearError('template')
              }}
              options={GRANT_TEMPLATES.map((x) => ({ value: x, label: t(`mcp.templates.${x}`) }))}
              style={{ display: 'flex', flexWrap: 'wrap', rowGap: tokens.space[1] }}
            />
          </FormField>

          {subjectType === 'department' && (
            <FormField label={t('mcp.departmentScope')} hint={t('mcp.includeSubHint')}>
              <Checkbox checked={includeSub} onChange={(e) => setIncludeSub(e.target.checked)}>
                {t('mcp.includeSub')}
              </Checkbox>
            </FormField>
          )}

          <Collapse
            ghost
            data-zk="grant-advanced"
            items={[
              {
                key: 'advanced',
                forceRender: true,
                label: t('mcp.advanced'),
                children: (
                  <Space orientation="vertical" size={tokens.space[3]} style={{ width: '100%' }}>
                    <FormField hint={t('mcp.allowToggleHint')}>
                      <Checkbox
                        data-zk="allow-enabled"
                        checked={allowEnabled}
                        onChange={(e) => {
                          setAllowEnabled(e.target.checked)
                          clearError('allow')
                        }}
                      >
                        {t('mcp.allowEnabled')}
                      </Checkbox>
                    </FormField>
                    {allowEnabled && (
                      <FormField
                        label={t('mcp.allowLabel')}
                        error={errorTextFor('allow')}
                        hint={allow.length === 0 ? t('mcp.allowEmptyWarning') : t('mcp.allowHint')}
                        htmlFor={allowId}
                      >
                        <Select
                          id={allowId}
                          mode="tags"
                          open={false}
                          tokenSeparators={[',', '，', '\n']}
                          value={allow}
                          onChange={(v: string[]) => {
                            setAllow(v)
                            clearError('allow')
                          }}
                          placeholder={t('mcp.toolPlaceholder')}
                          style={{ width: '100%' }}
                        />
                      </FormField>
                    )}
                    <FormField
                      label={t('mcp.denyLabel')}
                      error={errorTextFor('deny')}
                      hint={t('mcp.denyHint')}
                      htmlFor={denyId}
                    >
                      <Select
                        id={denyId}
                        mode="tags"
                        open={false}
                        tokenSeparators={[',', '，', '\n']}
                        value={deny}
                        onChange={(v: string[]) => {
                          setDeny(v)
                          clearError('deny')
                        }}
                        placeholder={t('mcp.toolPlaceholder')}
                        style={{ width: '100%' }}
                      />
                    </FormField>
                  </Space>
                ),
              },
            ]}
          />
        </Space>
      </div>
    </Modal>
  )
}

export { GrantDialog }
