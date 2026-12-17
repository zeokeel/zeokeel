// 完成多步任务后的轻提示 "要把这次做法存为技能吗？"（第 21.3.9 节，ADR-337 ④）：存为技能 → 我的技能页按该任务生成草稿；
// 不再提示 → 个人偏好 assistant.skillSuggest = false。

import { BulbOutlined } from '@ant-design/icons'
import { useQueryClient } from '@tanstack/react-query'
import { assistantThread, SKILL_SUGGEST_PREF, shouldSuggestSkill } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, tokens } from '@zeokeel/ui'
import { App, Button } from 'antd'
import { useState } from 'react'
import { useNavigate } from 'react-router'
import { PREFERENCES_KEY, usePreferences } from '../../../shared/preferences.ts'
import type { ChatEntry, ConversationState } from '../personalAssistant.ts'

export function SkillSuggestHintView({ onSave, onDismiss }: { onSave: () => void; onDismiss: () => void }) {
  const { t } = useTranslation()
  return (
    <div
      data-zk="skill-suggest"
      style={{
        display: 'flex',
        alignItems: 'center',
        flexWrap: 'wrap',
        gap: tokens.space[2],
        marginTop: tokens.space[1],
        fontSize: tokens.font.size.xs,
        color: cssVar('color.textSecondary'),
      }}
    >
      <BulbOutlined aria-hidden />
      <span>{t('mySkills.suggest.text')}</span>
      <Button size="small" type="link" style={{ padding: 0 }} onClick={onSave} data-action="skill-suggest-save">
        {t('mySkills.suggest.save')}
      </Button>
      <Button
        size="small"
        type="text"
        style={{ color: cssVar('color.textTertiary') }}
        onClick={onDismiss}
        data-action="skill-suggest-dismiss"
      >
        {t('mySkills.suggest.dismiss')}
      </Button>
    </div>
  )
}

/** 本任务是否加载过技能（用过技能的不再提示存为技能）。 */
function usedSkill(entries: readonly ChatEntry[], taskId: string): boolean {
  return entries.some((e) => e.taskId === taskId && e.kind === 'tool' && e.capabilityId === 'load_skill')
}

/** 本任务是否有写操作（有副作用的步骤：改数据、跑命令、写文件）；只查资料的问答不提示存为技能（U9）。 */
function hadWrite(entries: readonly ChatEntry[], taskId: string): boolean {
  return entries.some((e) => e.taskId === taskId && e.kind === 'tool' && e.sideEffect === true)
}

/** 回答操作栏下方的轻提示：只在对话最后一个已完成、≥3 步、有写操作、未用技能的任务下方显示。 */
export function SkillSuggestHint({
  chat,
  taskId,
  isLast,
}: {
  chat: ConversationState
  taskId: string
  isLast: boolean
}) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { message } = App.useApp()
  const prefs = usePreferences()
  const [hidden, setHidden] = useState(false)
  const show =
    isLast &&
    !hidden &&
    prefs.data !== undefined &&
    shouldSuggestSkill({
      steps: assistantThread.countSteps(chat.entries, taskId),
      done: chat.tasks?.[taskId]?.state === 'done',
      dismissed: prefs.data?.[SKILL_SUGGEST_PREF] === false,
      usedSkill: usedSkill(chat.entries, taskId),
      hadWrite: hadWrite(chat.entries, taskId),
    })
  if (!show) return null
  return (
    <SkillSuggestHintView
      onSave={() => {
        setHidden(true)
        navigate(`/assistant/skills?fromTask=${encodeURIComponent(taskId)}`)
      }}
      onDismiss={() => {
        setHidden(true)
        qc.setQueryData(PREFERENCES_KEY, (old: Record<string, unknown> | undefined) => ({
          ...old,
          [SKILL_SUGGEST_PREF]: false,
        }))
        void client
          .call('platform.ui.preferences.set', { key: SKILL_SUGGEST_PREF, value: false })
          .then(() => void message.info(t('mySkills.suggest.dismissed')))
          .catch(() => qc.invalidateQueries({ queryKey: PREFERENCES_KEY }))
      }}
    />
  )
}
