// 技能创建/编辑表单（业务表单 + 高级 YAML 选项）。

import { useQuery } from '@tanstack/react-query'
import { ApiError } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, FormField, tokens } from '@zeokeel/ui'
import { Alert, App, Button, Collapse, Input, Radio, Select, Space } from 'antd'
import { useId, useState } from 'react'
import { DepartmentSelect } from '../../../shared/pickers.tsx'
import { idem } from '../../../shared/useAction.ts'
import type { AdminScope } from '../adminScope.ts'
import {
  apiVersionFromError,
  buildSkillSpec,
  DEFAULT_SKILL_API_VERSION,
  newSkillName,
  parseSkillBasic,
  type SkillBasic,
  skillBasicProblems,
} from '../skillBasic.ts'
import { skillSpecTemplate } from '../skillLogic.ts'
import {
  createSkill,
  type SkillField,
  type SkillFormError,
  type SkillForm as SkillFormValues,
  type SkillItem,
  type SkillScopeLevel,
  skillFormInput,
  skillScopeOptions,
  updateSkill,
} from '../skillsAdmin.ts'

/**
 * 创建 / 编辑技能的表单（U6，ADR-370）：默认是业务表单（技能名称、什么时候用、怎么做、可以使用的操作），
 * 平台生成技能定义；"高级选项" 里可以改英文标识、直接编辑定义（YAML）。手写的定义（含业务表单不支持的字段）
 * 编辑时直接打开 YAML。校验失败行内展示、提交失败保留输入；编辑走 update（按 name 生成新版本，原分发复制到新版本）。
 */
export function SkillEditorForm({
  mode,
  initial,
  orgAdmin,
  scope,
  item,
  onClose,
  onSaved,
}: {
  mode: 'create' | 'update'
  initial: SkillFormValues
  orgAdmin: boolean
  scope: AdminScope | undefined
  item: SkillItem | null
  onClose: () => void
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const { message } = App.useApp()
  const parsed = initial.spec ? parseSkillBasic(initial.spec) : undefined
  const [form, setForm] = useState<SkillFormValues>(() =>
    mode === 'create' && !initial.name ? { ...initial, name: newSkillName() } : initial,
  )
  const [yaml, setYaml] = useState(mode === 'update' && !parsed)
  const [basic, setBasic] = useState<SkillBasic>(
    () => parsed?.basic ?? { title: '', when: '', prompt: '', capabilities: [] },
  )
  const [apiVersion, setApiVersion] = useState(parsed?.apiVersion ?? DEFAULT_SKILL_API_VERSION)
  const [basicErrors, setBasicErrors] = useState<Partial<Record<'title' | 'when' | 'prompt', true>>>({})
  const [clientErrors, setClientErrors] = useState<Partial<Record<SkillField, SkillFormError>>>({})
  const [serverErrors, setServerErrors] = useState<Partial<Record<SkillField, string>>>({})
  const [submitError, setSubmitError] = useState<unknown>(undefined)
  const [submitting, setSubmitting] = useState(false)
  const nameId = useId()
  const deptId = useId()
  const specId = useId()
  const titleId = useId()
  const whenId = useId()
  const promptId = useId()
  const capsQ = useQuery({
    queryKey: ['capabilities'],
    staleTime: 300_000,
    queryFn: async () => await client.capabilities(),
  })
  const capOptions = (capsQ.data ?? [])
    .filter((c) => !!c.title && c.title !== c.id)
    .map((c) => ({ value: c.id, label: c.title as string }))
  for (const id of basic.capabilities)
    if (!capOptions.some((o) => o.value === id)) capOptions.push({ value: id, label: id })

  const scopeOptions = skillScopeOptions({ orgAdmin, editingLevel: item?.scopeLevel })
  const allowed = orgAdmin ? scope?.depts : undefined
  const defaultRoot = orgAdmin && scope ? [...scope.roots][0] : undefined

  const clearField = (field: SkillField) => {
    setClientErrors((prev) => {
      if (!(field in prev)) return prev
      const next = { ...prev }
      delete next[field]
      return next
    })
    setServerErrors((prev) => {
      if (!(field in prev)) return prev
      const next = { ...prev }
      delete next[field]
      return next
    })
  }
  const errorFor = (field: SkillField): string | undefined =>
    serverErrors[field] ?? (clientErrors[field] ? t(`skillsAdmin.err.${clientErrors[field]}`) : undefined)
  const setB = (patch: Partial<SkillBasic>) => {
    setBasic((b) => ({ ...b, ...patch }))
    setBasicErrors((e) => {
      const next = { ...e }
      for (const k of Object.keys(patch)) delete next[k as 'title']
      return next
    })
  }

  const save = async (values: SkillFormValues) => {
    const built = skillFormInput(values, mode)
    if (!built.ok) {
      setClientErrors(built.errors)
      return 'invalid' as const
    }
    setClientErrors({})
    const out =
      mode === 'create'
        ? await createSkill(client, built.input, idem())
        : await updateSkill(client, built.input, idem())
    void message.success(
      mode === 'create' ? t('skillsAdmin.created') : t('skillsAdmin.updated', { version: out.version }),
    )
    onSaved()
    onClose()
    return 'ok' as const
  }

  const submit = async () => {
    setSubmitError(undefined)
    setServerErrors({})
    if (!yaml) {
      const problems = skillBasicProblems(basic)
      setBasicErrors(problems)
      if (Object.keys(problems).length > 0) return
    }
    setSubmitting(true)
    try {
      let values = yaml ? form : { ...form, spec: buildSkillSpec(form.name.trim(), basic, apiVersion) }
      try {
        await save(values)
      } catch (e) {
        // 业务表单：服务端提示本部署的 API 组时，改用它自动重试一次（管理员不需要知道这个字段）
        const fix =
          !yaml && e instanceof ApiError
            ? e.fieldErrors.map((fe) => apiVersionFromError(fe.message)).find(Boolean)
            : undefined
        if (!fix) throw e
        setApiVersion(fix)
        values = { ...form, spec: buildSkillSpec(form.name.trim(), basic, fix) }
        await save(values)
      }
    } catch (e) {
      // 失败保留输入：只展示错误（字段级行内 / 其余顶部 Alert），不重置表单
      if (e instanceof ApiError && e.fieldErrors.length > 0) {
        const fieldErrors: Partial<Record<SkillField, string>> = {}
        let leftover = false
        for (const fe of e.fieldErrors) {
          if (fe.field === 'name') fieldErrors.name = fe.message
          else if (fe.field === 'spec' && yaml) fieldErrors.spec = fe.message
          else if (fe.field === 'scope' || fe.field === 'ownerDeptId') fieldErrors.scope = fe.message
          else leftover = true
        }
        setServerErrors(fieldErrors)
        if (leftover || (!fieldErrors.name && !fieldErrors.spec && !fieldErrors.scope)) setSubmitError(e)
      } else {
        setSubmitError(e)
      }
    } finally {
      setSubmitting(false)
    }
  }

  const toYaml = () => {
    setForm((f) => ({ ...f, spec: buildSkillSpec(f.name.trim(), basic, apiVersion) }))
    setYaml(true)
  }
  const backToBasic = parseSkillBasic(form.spec)
  const toBasic = () => {
    if (!backToBasic) return
    setBasic(backToBasic.basic)
    setApiVersion(backToBasic.apiVersion)
    setYaml(false)
  }

  const nameField =
    mode === 'create' ? (
      <FormField
        label={t('skillsAdmin.form.name')}
        required
        error={errorFor('name')}
        hint={t('skillsAdmin.form.nameHint')}
        htmlFor={nameId}
      >
        <Input
          id={nameId}
          data-zk="skill-name-input"
          value={form.name}
          onChange={(e) => {
            setForm((f) => ({ ...f, name: e.target.value }))
            clearField('name')
          }}
          disabled={submitting}
          autoComplete="off"
          placeholder="contract-review"
        />
      </FormField>
    ) : (
      <FormField
        label={t('skillsAdmin.form.name')}
        error={errorFor('name')}
        hint={t('skillsAdmin.form.nameReadonlyHint')}
        htmlFor={nameId}
      >
        <Input id={nameId} value={form.name} disabled />
      </FormField>
    )

  const yamlField = (
    <FormField
      label={t('skillsAdmin.form.spec')}
      required
      error={errorFor('spec')}
      hint={t('skillsAdmin.form.specHint')}
      htmlFor={specId}
    >
      <Space orientation="vertical" size={tokens.space[2]} style={{ width: '100%' }}>
        <Space wrap>
          <Button
            size="small"
            data-action="fill-spec-example"
            onClick={() => {
              setForm((f) => ({ ...f, spec: skillSpecTemplate(f.name) }))
              clearField('spec')
            }}
            disabled={submitting}
          >
            {t('skillsAdmin.form.fillExample')}
          </Button>
          {backToBasic && (
            <Button size="small" type="link" data-action="skill-back-basic" onClick={toBasic}>
              {t('skillsAdmin.form.backToBasic')}
            </Button>
          )}
        </Space>
        <Input.TextArea
          id={specId}
          data-zk="skill-spec-input"
          value={form.spec}
          onChange={(e) => {
            setForm((f) => ({ ...f, spec: e.target.value }))
            clearField('spec')
          }}
          placeholder={skillSpecTemplate(form.name || 'my-skill')}
          autoSize={{ minRows: 12, maxRows: 24 }}
          style={{ fontFamily: tokens.font.familyMono, fontSize: tokens.font.size.base }}
          disabled={submitting}
        />
      </Space>
    </FormField>
  )

  return (
    <div data-zk="skill-form" data-mode={yaml ? 'yaml' : 'basic'}>
      <Space orientation="vertical" size={tokens.space[4]} style={{ width: '100%' }}>
        {mode === 'update' && (
          <Alert type="info" showIcon data-zk="skill-update-notice" title={t('skillsAdmin.updateNotice')} />
        )}
        {yaml && mode === 'update' && !parsed && (
          <Alert type="warning" showIcon data-zk="skill-yaml-only" title={t('skillsAdmin.form.yamlOnly')} />
        )}

        {!yaml && (
          <>
            <FormField
              label={t('skillsAdmin.form.title')}
              required
              error={basicErrors.title ? t('skillsAdmin.err.titleRequired') : undefined}
              htmlFor={titleId}
            >
              <Input
                id={titleId}
                data-zk="skill-title-input"
                value={basic.title}
                maxLength={60}
                placeholder={t('skillsAdmin.form.titlePlaceholder')}
                onChange={(e) => setB({ title: e.target.value })}
                disabled={submitting}
              />
            </FormField>
            <FormField
              label={t('skillsAdmin.form.when')}
              required
              error={basicErrors.when ? t('skillsAdmin.err.whenRequired') : undefined}
              hint={t('skillsAdmin.form.whenHint')}
              htmlFor={whenId}
            >
              <Input
                id={whenId}
                data-zk="skill-when-input"
                value={basic.when}
                placeholder={t('skillsAdmin.form.whenPlaceholder')}
                onChange={(e) => setB({ when: e.target.value })}
                disabled={submitting}
              />
            </FormField>
            <FormField
              label={t('skillsAdmin.form.prompt')}
              required
              error={basicErrors.prompt ? t('skillsAdmin.err.promptRequired') : undefined}
              hint={t('skillsAdmin.form.promptHint')}
              htmlFor={promptId}
            >
              <Input.TextArea
                id={promptId}
                data-zk="skill-prompt-input"
                value={basic.prompt}
                placeholder={t('skillsAdmin.form.promptPlaceholder')}
                autoSize={{ minRows: 6, maxRows: 18 }}
                onChange={(e) => setB({ prompt: e.target.value })}
                disabled={submitting}
              />
            </FormField>
            <FormField label={t('skillsAdmin.form.capabilities')} hint={t('skillsAdmin.form.capabilitiesHint')}>
              <Select
                mode="multiple"
                allowClear
                data-zk="skill-caps-select"
                aria-label={t('skillsAdmin.form.capabilities')}
                placeholder={t('skillsAdmin.form.capabilitiesPlaceholder')}
                value={basic.capabilities}
                options={capOptions}
                loading={capsQ.isPending}
                showSearch={{ optionFilterProp: 'label' }}
                onChange={(v: string[]) => setB({ capabilities: v })}
                disabled={submitting}
              />
            </FormField>
          </>
        )}

        <FormField
          label={t('skillsAdmin.form.scope')}
          error={form.scopeLevel === 'department' ? undefined : errorFor('scope')}
          hint={orgAdmin ? t('skillsAdmin.form.scopeOrgHint') : t('skillsAdmin.form.scopeHint')}
        >
          <Radio.Group
            aria-label={t('skillsAdmin.form.scope')}
            data-zk="skill-scope-group"
            value={form.scopeLevel}
            options={scopeOptions.map((level) => ({ value: level, label: t(`skillsAdmin.scope.${level}`) }))}
            onChange={(e) => {
              const level = e.target.value as SkillScopeLevel
              setForm((f) => ({
                ...f,
                scopeLevel: level,
                ownerDeptId: level === 'department' ? (f.ownerDeptId ?? defaultRoot) : undefined,
              }))
              clearField('scope')
            }}
          />
        </FormField>

        {form.scopeLevel === 'department' && (
          <FormField label={t('skillsAdmin.form.ownerDept')} required error={errorFor('scope')} htmlFor={deptId}>
            <DepartmentSelect
              id={deptId}
              aria-label={t('skillsAdmin.form.ownerDept')}
              placeholder={t('skillsAdmin.form.ownerDeptPlaceholder')}
              value={form.ownerDeptId ?? null}
              onChange={(v) => {
                setForm((f) => ({ ...f, ownerDeptId: typeof v === 'string' ? v : undefined }))
                clearField('scope')
              }}
              {...(allowed ? { allowed } : {})}
            />
          </FormField>
        )}

        {yaml ? (
          <>
            {nameField}
            {yamlField}
          </>
        ) : (
          <Collapse
            ghost
            size="small"
            data-zk="skill-advanced"
            defaultActiveKey={errorFor('name') ? ['adv'] : []}
            items={[
              {
                key: 'adv',
                label: t('skillsAdmin.form.advanced'),
                children: (
                  <Space orientation="vertical" size={tokens.space[3]} style={{ width: '100%' }}>
                    {nameField}
                    <div>
                      <Button size="small" data-action="skill-to-yaml" onClick={toYaml} disabled={submitting}>
                        {t('skillsAdmin.form.advancedYaml')}
                      </Button>
                      <div
                        style={{
                          marginTop: tokens.space[1],
                          fontSize: tokens.font.size.xs,
                          color: cssVar('color.textTertiary'),
                        }}
                      >
                        {t('skillsAdmin.form.advancedYamlHint')}
                      </div>
                    </div>
                  </Space>
                ),
              },
            ]}
          />
        )}

        {submitError !== undefined && (
          <Alert type="error" showIcon data-zk="skill-form-error" title={errorText(t, submitError)} />
        )}

        <Space wrap>
          <Button onClick={onClose} disabled={submitting}>
            {t('skillsAdmin.form.cancel')}
          </Button>
          <Button type="primary" data-action="skill-save" loading={submitting} onClick={() => void submit()}>
            {mode === 'create' ? t('skillsAdmin.form.save') : t('skillsAdmin.saveVersion')}
          </Button>
        </Space>
      </Space>
    </div>
  )
}
