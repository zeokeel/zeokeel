// 技能编辑器（第 21.3.9 节，ADR-335～337）：基本信息、开始前需要的信息、步骤（门控）、做完应该得到、补充指引、附件、经验笔记。
// 步骤门控 / 输入输出 / 经验笔记的思路参考 SOP.md（MIT），只借鉴思路。团队技能只读。

import { ArrowDownOutlined, ArrowUpOutlined, DeleteOutlined, PlusOutlined } from '@ant-design/icons'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  ApiError,
  emptySkillForm,
  formFromDetail,
  getMySkill,
  MY_SKILLS_KEY,
  type MySkillDetail,
  mySkillKey,
  type SkillForm,
  type SkillFormProblems,
  type SkillGate,
  type SkillOutputKind,
  saveMySkill,
  skillFormProblems,
  skillFormToInput,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, ErrorState, errorText, px, tokens } from '@zeokeel/ui'
import { Alert, App, Button, Checkbox, Drawer, Form, Input, Select, Skeleton, Space, Typography } from 'antd'
import { type ReactNode, useEffect, useState } from 'react'
import { useApps } from '../../../shared/apps.ts'
import { idem } from '../../../shared/useAction.ts'

const GATES: SkillGate[] = ['auto', 'checkpoint', 'confirm']
const OUTPUT_KINDS: SkillOutputKind[] = ['file', 'record', 'message']

function Section({ title, help, children, zk }: { title: string; help?: string; children: ReactNode; zk: string }) {
  return (
    <section data-zk={zk} style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
      <div>
        <Typography.Text strong>{title}</Typography.Text>
        {help && <div style={{ fontSize: tokens.font.size.xs, color: cssVar('color.textSecondary') }}>{help}</div>}
      </div>
      {children}
    </section>
  )
}

function rowBox(): React.CSSProperties {
  return {
    display: 'flex',
    gap: tokens.space[2],
    alignItems: 'flex-start',
    padding: tokens.space[2],
    border: `solid ${cssVar('color.border')}`,
    borderWidth: 1,
    borderRadius: tokens.radius.control,
    flexWrap: 'wrap',
  }
}

function move<T>(list: readonly T[], i: number, d: -1 | 1): T[] {
  const j = i + d
  if (j < 0 || j >= list.length) return [...list]
  const out = [...list]
  const a = out[i] as T
  out[i] = out[j] as T
  out[j] = a
  return out
}

/** 受控的编辑表单（抽屉与测试共用）。 */
export function SkillEditorForm({
  value,
  onChange,
  draft,
  readOnly = false,
  showProblems = false,
  apps,
}: {
  value: SkillForm
  onChange: (f: SkillForm) => void
  /** 来自对话生成的草稿：model = 助理整理，basic = 模型不可用时的基础草稿。 */
  draft?: 'model' | 'basic' | undefined
  readOnly?: boolean
  showProblems?: boolean
  /** 团队技能会用到的应用名（只读时显示）。 */
  apps?: string[]
}) {
  const { t } = useTranslation()
  const problems: SkillFormProblems = showProblems ? skillFormProblems(value) : {}
  const set = (p: Partial<SkillForm>) => onChange({ ...value, ...p })
  const err = (k: keyof SkillFormProblems) =>
    problems[k]
      ? {
          validateStatus: 'error' as const,
          // 用 extra 而不是 help：help 有出场动画，首帧（含服务端渲染）不显示
          extra: (
            <Typography.Text type="danger" data-zk="skill-field-error">
              {t(`mySkills.editor.problems.${k}.${problems[k]}`)}
            </Typography.Text>
          ),
        }
      : {}
  const iconBtn = (label: string, icon: ReactNode, onClick: () => void, action: string, disabled = false) => (
    <Button
      type="text"
      size="small"
      aria-label={label}
      title={label}
      icon={icon}
      onClick={onClick}
      disabled={disabled}
      data-action={action}
    />
  )

  return (
    <Form layout="vertical" disabled={readOnly} component="div" data-zk="skill-editor">
      <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[5] }}>
        {readOnly && <Alert type="info" showIcon title={t('mySkills.editor.teamReadOnly')} />}
        {draft && (
          <Alert
            type={draft === 'basic' ? 'warning' : 'info'}
            showIcon
            data-zk="skill-draft-hint"
            title={draft === 'basic' ? t('mySkills.editor.draftBasic') : t('mySkills.editor.draftHint')}
          />
        )}
        <Section zk="skill-basics" title={t('mySkills.editor.basics')}>
          <Form.Item label={t('mySkills.editor.name')} required {...err('title')} style={{ marginBottom: 0 }}>
            <Input
              value={value.title}
              maxLength={60}
              placeholder={t('mySkills.editor.namePh')}
              onChange={(e) => set({ title: e.target.value })}
              data-zk="skill-title"
            />
          </Form.Item>
          {(!readOnly || value.description) && (
            <Form.Item label={t('mySkills.editor.description')} style={{ marginBottom: 0 }}>
              <Input
                value={value.description}
                maxLength={200}
                placeholder={t('mySkills.editor.descriptionPh')}
                onChange={(e) => set({ description: e.target.value })}
              />
            </Form.Item>
          )}
          <Form.Item
            label={t('mySkills.editor.when')}
            required
            extra={problems.when || readOnly ? undefined : t('mySkills.editor.whenHelp')}
            {...err('when')}
            style={{ marginBottom: 0 }}
          >
            <Input.TextArea
              value={value.when}
              maxLength={300}
              autoSize={{ minRows: 1, maxRows: 4 }}
              placeholder={t('mySkills.editor.whenPh')}
              onChange={(e) => set({ when: e.target.value })}
              data-zk="skill-when"
            />
          </Form.Item>
          {apps && apps.length > 0 && (
            <div>
              <Typography.Text type="secondary">{t('mySkills.editor.apps')}：</Typography.Text>
              {apps.join('、')}
            </div>
          )}
        </Section>

        {(!readOnly || value.inputs.length > 0) && (
          <Section
            zk="skill-inputs"
            title={t('mySkills.editor.inputs')}
            help={readOnly ? undefined : t('mySkills.editor.inputsHelp')}
          >
            {value.inputs.map((inp, i) => (
              // biome-ignore lint/suspicious/noArrayIndexKey: 列表项无稳定 ID，按位置编辑
              <div key={i} style={rowBox()} data-zk="skill-input">
                <Input
                  style={{ flex: `1 1 ${px(140)}` }}
                  value={inp.name}
                  maxLength={60}
                  placeholder={t('mySkills.editor.inputName')}
                  onChange={(e) =>
                    set({ inputs: value.inputs.map((x, k) => (k === i ? { ...x, name: e.target.value } : x)) })
                  }
                />
                <Input
                  style={{ flex: `2 1 ${px(200)}` }}
                  value={inp.description}
                  maxLength={200}
                  placeholder={t('mySkills.editor.inputDesc')}
                  onChange={(e) =>
                    set({ inputs: value.inputs.map((x, k) => (k === i ? { ...x, description: e.target.value } : x)) })
                  }
                />
                <Checkbox
                  checked={inp.required}
                  onChange={(e) =>
                    set({ inputs: value.inputs.map((x, k) => (k === i ? { ...x, required: e.target.checked } : x)) })
                  }
                >
                  {t('mySkills.editor.inputRequired')}
                </Checkbox>
                {!readOnly &&
                  iconBtn(
                    t('mySkills.editor.remove'),
                    <DeleteOutlined />,
                    () => set({ inputs: value.inputs.filter((_, k) => k !== i) }),
                    'skill-remove-input',
                  )}
              </div>
            ))}
            {!readOnly && value.inputs.length < 20 && (
              <Button
                type="dashed"
                icon={<PlusOutlined />}
                onClick={() => set({ inputs: [...value.inputs, { name: '', description: '', required: true }] })}
                data-action="skill-add-input"
              >
                {t('mySkills.editor.addInput')}
              </Button>
            )}
          </Section>
        )}

        {(!readOnly || value.steps.length > 0) && (
          <Section
            zk="skill-steps"
            title={t('mySkills.editor.steps')}
            help={readOnly ? undefined : t('mySkills.editor.stepsHelp')}
          >
            {problems.instructions && (
              <Typography.Text type="danger">{t('mySkills.editor.problems.instructions.required')}</Typography.Text>
            )}
            {value.steps.map((st, i) => (
              // biome-ignore lint/suspicious/noArrayIndexKey: 列表项无稳定 ID，按位置编辑
              <div key={i} style={rowBox()} data-zk="skill-step" data-gate={st.gate}>
                <span
                  style={{
                    minWidth: 24,
                    paddingTop: tokens.space[1],
                    color: cssVar('color.textSecondary'),
                    fontVariantNumeric: 'tabular-nums',
                  }}
                >
                  {i + 1}.
                </span>
                <div style={{ flex: `1 1 ${px(260)}`, display: 'flex', flexDirection: 'column', gap: tokens.space[1] }}>
                  <Input
                    value={st.title}
                    maxLength={200}
                    placeholder={t('mySkills.editor.stepTitle')}
                    onChange={(e) =>
                      set({ steps: value.steps.map((x, k) => (k === i ? { ...x, title: e.target.value } : x)) })
                    }
                  />
                  <Input.TextArea
                    value={st.detail}
                    maxLength={2000}
                    autoSize={{ minRows: 1, maxRows: 6 }}
                    placeholder={t('mySkills.editor.stepDetail')}
                    onChange={(e) =>
                      set({ steps: value.steps.map((x, k) => (k === i ? { ...x, detail: e.target.value } : x)) })
                    }
                  />
                </div>
                <Select
                  style={{ width: tokens.control.width.sm }}
                  value={st.gate}
                  aria-label={t('mySkills.editor.steps')}
                  onChange={(g: SkillGate) =>
                    set({ steps: value.steps.map((x, k) => (k === i ? { ...x, gate: g } : x)) })
                  }
                  options={GATES.map((g) => ({
                    value: g,
                    label: <span title={t(`mySkills.editor.gateHelp.${g}`)}>{t(`mySkills.editor.gate.${g}`)}</span>,
                  }))}
                  data-zk="skill-step-gate"
                />
                {!readOnly && (
                  <Space size={0}>
                    {iconBtn(
                      t('mySkills.editor.moveUp'),
                      <ArrowUpOutlined />,
                      () => set({ steps: move(value.steps, i, -1) }),
                      'skill-step-up',
                      i === 0,
                    )}
                    {iconBtn(
                      t('mySkills.editor.moveDown'),
                      <ArrowDownOutlined />,
                      () => set({ steps: move(value.steps, i, 1) }),
                      'skill-step-down',
                      i === value.steps.length - 1,
                    )}
                    {iconBtn(
                      t('mySkills.editor.remove'),
                      <DeleteOutlined />,
                      () => set({ steps: value.steps.filter((_, k) => k !== i) }),
                      'skill-remove-step',
                    )}
                  </Space>
                )}
              </div>
            ))}
            {!readOnly && value.steps.length < 30 && (
              <Button
                type="dashed"
                icon={<PlusOutlined />}
                onClick={() => set({ steps: [...value.steps, { title: '', detail: '', gate: 'auto' }] })}
                data-action="skill-add-step"
              >
                {t('mySkills.editor.addStep')}
              </Button>
            )}
          </Section>
        )}

        {(!readOnly || value.outputs.length > 0) && (
          <Section
            zk="skill-outputs"
            title={t('mySkills.editor.outputs')}
            help={readOnly ? undefined : t('mySkills.editor.outputsHelp')}
          >
            {value.outputs.map((o, i) => (
              // biome-ignore lint/suspicious/noArrayIndexKey: 列表项无稳定 ID，按位置编辑
              <div key={i} style={rowBox()} data-zk="skill-output">
                <Select
                  style={{ width: tokens.control.width.sm }}
                  value={o.kind}
                  onChange={(k: SkillOutputKind) =>
                    set({ outputs: value.outputs.map((x, j) => (j === i ? { ...x, kind: k } : x)) })
                  }
                  options={OUTPUT_KINDS.map((k) => ({ value: k, label: t(`mySkills.editor.outputKind.${k}`) }))}
                />
                <Input
                  style={{ flex: `1 1 ${px(220)}` }}
                  value={o.description}
                  maxLength={200}
                  placeholder={t('mySkills.editor.outputDesc')}
                  onChange={(e) =>
                    set({ outputs: value.outputs.map((x, j) => (j === i ? { ...x, description: e.target.value } : x)) })
                  }
                />
                {!readOnly &&
                  iconBtn(
                    t('mySkills.editor.remove'),
                    <DeleteOutlined />,
                    () => set({ outputs: value.outputs.filter((_, j) => j !== i) }),
                    'skill-remove-output',
                  )}
              </div>
            ))}
            {!readOnly && value.outputs.length < 10 && (
              <Button
                type="dashed"
                icon={<PlusOutlined />}
                onClick={() => set({ outputs: [...value.outputs, { kind: 'file', description: '' }] })}
                data-action="skill-add-output"
              >
                {t('mySkills.editor.addOutput')}
              </Button>
            )}
          </Section>
        )}

        {(!readOnly || value.instructions.trim() !== '') && (
          <Section zk="skill-instructions" title={t('mySkills.editor.instructions')}>
            <Input.TextArea
              value={value.instructions}
              maxLength={20000}
              autoSize={{ minRows: 3, maxRows: 14 }}
              placeholder={t('mySkills.editor.instructionsPh')}
              onChange={(e) => set({ instructions: e.target.value })}
              data-zk="skill-instructions-input"
            />
          </Section>
        )}

        {(!readOnly || value.files.length > 0) && (
          <Section
            zk="skill-files"
            title={t('mySkills.editor.files')}
            help={readOnly ? undefined : t('mySkills.editor.filesHelp')}
          >
            {problems.files && (
              <Typography.Text type="danger">{t('mySkills.editor.problems.files.invalid')}</Typography.Text>
            )}
            {value.files.map((f, i) => (
              // biome-ignore lint/suspicious/noArrayIndexKey: 列表项无稳定 ID，按位置编辑
              <div key={i} style={{ ...rowBox(), flexDirection: 'column', alignItems: 'stretch' }} data-zk="skill-file">
                <div style={{ display: 'flex', gap: tokens.space[2] }}>
                  <Input
                    value={f.name}
                    maxLength={100}
                    placeholder={t('mySkills.editor.fileName')}
                    onChange={(e) =>
                      set({ files: value.files.map((x, j) => (j === i ? { ...x, name: e.target.value } : x)) })
                    }
                    style={{ fontFamily: tokens.font.familyMono }}
                  />
                  {!readOnly &&
                    iconBtn(
                      t('mySkills.editor.remove'),
                      <DeleteOutlined />,
                      () => set({ files: value.files.filter((_, j) => j !== i) }),
                      'skill-remove-file',
                    )}
                </div>
                <Input.TextArea
                  value={f.content}
                  autoSize={{ minRows: 3, maxRows: 12 }}
                  placeholder={t('mySkills.editor.fileContent')}
                  onChange={(e) =>
                    set({ files: value.files.map((x, j) => (j === i ? { ...x, content: e.target.value } : x)) })
                  }
                  style={{ fontFamily: tokens.font.familyMono, fontSize: tokens.font.size.xs }}
                />
              </div>
            ))}
            {!readOnly && value.files.length < 10 && (
              <Button
                type="dashed"
                icon={<PlusOutlined />}
                onClick={() => set({ files: [...value.files, { name: '', content: '' }] })}
                data-action="skill-add-file"
              >
                {t('mySkills.editor.addFile')}
              </Button>
            )}
          </Section>
        )}

        {!readOnly && (
          <Section
            zk="skill-notes"
            title={t('mySkills.editor.notes')}
            help={readOnly ? undefined : t('mySkills.editor.notesHelp')}
          >
            {value.notes.length === 0 ? (
              <Typography.Text type="secondary">{t('mySkills.editor.notesEmpty')}</Typography.Text>
            ) : (
              value.notes.map((n, i) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: 列表项无稳定 ID，按位置编辑
                <div key={i} style={rowBox()} data-zk="skill-note">
                  <Input.TextArea
                    style={{ flex: `1 1 ${px(260)}` }}
                    value={n.text}
                    maxLength={300}
                    autoSize={{ minRows: 1, maxRows: 4 }}
                    onChange={(e) =>
                      set({ notes: value.notes.map((x, j) => (j === i ? { ...x, text: e.target.value } : x)) })
                    }
                  />
                  {n.verified && (
                    <Typography.Text
                      type="secondary"
                      style={{ fontSize: tokens.font.size.xs, paddingTop: tokens.space[1] }}
                    >
                      {t('mySkills.editor.verified', { month: n.verified })}
                    </Typography.Text>
                  )}
                  {iconBtn(
                    t('mySkills.editor.remove'),
                    <DeleteOutlined />,
                    () => set({ notes: value.notes.filter((_, j) => j !== i) }),
                    'skill-remove-note',
                  )}
                </div>
              ))
            )}
          </Section>
        )}
      </div>
    </Form>
  )
}

/** 能力 ID → 应用名（排除平台内置能力；未知应用不显示键名）。 */
function appsOf(caps: readonly string[] | undefined, appName: (k: string) => string | undefined): string[] {
  const out: string[] = []
  for (const c of caps ?? []) {
    const key = c.split('.')[0] ?? ''
    if (!key || key === 'platform' || key === 'file' || key === 'browser') continue
    const n = appName(key)
    if (n && !out.includes(n)) out.push(n)
  }
  return out
}

export type SkillEditorTarget =
  | { mode: 'create' }
  | { mode: 'edit'; id: string }
  | { mode: 'view'; id: string }
  | { mode: 'draft'; form: SkillForm; generated: 'model' | 'basic'; conversationIds?: string[]; taskIds?: string[] }

/** 编辑抽屉：新建 / 编辑个人技能、查看团队技能、确认对话生成的草稿。 */
export function SkillEditorDrawer({
  target,
  onClose,
  onSaved,
}: {
  target: SkillEditorTarget | undefined
  onClose: () => void
  onSaved: (d: MySkillDetail) => void
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const apps = useApps()
  const id = target && (target.mode === 'edit' || target.mode === 'view') ? target.id : undefined
  const detail = useQuery({
    queryKey: mySkillKey(id ?? ''),
    enabled: !!id,
    queryFn: ({ signal }) => getMySkill(client, id ?? '', { signal }),
  })
  const [form, setForm] = useState<SkillForm>(emptySkillForm())
  const [showProblems, setShowProblems] = useState(false)
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState<string | undefined>()

  useEffect(() => {
    setShowProblems(false)
    setSaveError(undefined)
    if (!target) return
    if (target.mode === 'create') setForm(emptySkillForm())
    else if (target.mode === 'draft') setForm(target.form)
  }, [target])
  useEffect(() => {
    if (detail.data && id && detail.data.id === id) setForm(formFromDetail(detail.data))
  }, [detail.data, id])

  const readOnly = target?.mode === 'view' || detail.data?.source === 'team'
  const title =
    target?.mode === 'create' || target?.mode === 'draft'
      ? t('mySkills.editor.createTitle')
      : readOnly
        ? t('mySkills.editor.viewTitle')
        : t('mySkills.editor.editTitle')
  const appName = (k: string) => (apps.data ?? []).find((a: { key: string; name?: string }) => a.key === k)?.name

  const save = async () => {
    setShowProblems(true)
    if (Object.keys(skillFormProblems(form)).length > 0) return
    setSaving(true)
    setSaveError(undefined)
    try {
      const out = await saveMySkill(
        client,
        skillFormToInput(form, {
          ...(id ? { id } : {}),
          ...(target?.mode === 'draft' && target.conversationIds
            ? { sourceConversationIds: target.conversationIds }
            : {}),
          ...(target?.mode === 'draft' && target.taskIds ? { sourceTaskIds: target.taskIds } : {}),
        }),
        idem(),
      )
      qc.setQueryData(mySkillKey(out.id), out)
      void qc.invalidateQueries({ queryKey: MY_SKILLS_KEY })
      void message.success(t('mySkills.editor.saved'))
      onSaved(out)
    } catch (e) {
      setSaveError(e instanceof ApiError && e.code === 'validation_failed' ? e.message : errorText(t, e))
    } finally {
      setSaving(false)
    }
  }

  const loading = !!id && detail.isPending
  return (
    <Drawer
      open={!!target}
      title={title}
      width={760}
      onClose={onClose}
      destroyOnHidden
      data-zk="skill-editor-drawer"
      footer={
        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: tokens.space[2] }}>
          <Button onClick={onClose} data-action="skill-editor-cancel">
            {readOnly ? t('mySkills.editor.close') : t('mySkills.editor.cancel')}
          </Button>
          {!readOnly && (
            <Button
              type="primary"
              loading={saving}
              disabled={loading}
              onClick={() => void save()}
              data-action="skill-save"
            >
              {t('mySkills.editor.save')}
            </Button>
          )}
        </div>
      }
    >
      {id && detail.isError && !detail.data ? (
        <ErrorState error={detail.error} onRetry={() => void detail.refetch()} />
      ) : loading ? (
        <Skeleton active paragraph={{ rows: 10 }} />
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[3] }}>
          {saveError && <Alert type="error" showIcon title={saveError} data-zk="skill-save-error" />}
          <SkillEditorForm
            value={form}
            onChange={setForm}
            draft={target?.mode === 'draft' ? target.generated : undefined}
            readOnly={readOnly}
            showProblems={showProblems}
            apps={readOnly ? appsOf(detail.data?.capabilities, appName) : undefined}
          />
        </div>
      )}
    </Drawer>
  )
}
