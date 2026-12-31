import { useTranslation } from '@zeokeel/i18n'
import { useMe } from '@zeokeel/renderer'
import { cssVar, px, tokens } from '@zeokeel/ui'
import { Segmented } from 'antd'
import { type ReactNode, useState } from 'react'
import { useNavigate } from 'react-router'
import { useRecent } from '../../shared/recent.ts'
import { useConsoleContext, useTemplates } from '../../shell/useConsole.ts'
import {
  HomeNotice,
  NextStepsView,
  RecentView,
  TodoStripView,
  useAssistantStatus,
  useNextSteps,
  useTodoTiles,
} from '../workbench/HomeSections.tsx'
import { homeReveal, type StepId } from '../workbench/homeLogic.ts'
import { QuickCreate } from '../workbench/QuickCreate.tsx'
import { AgentAvatar, useAgentProfile } from './AgentAvatar.tsx'
import { greetingPeriod } from './aiwork.ts'
import './aiwork.css'

type Mode = 'chat' | 'build'

/**
 * AI 首页（取消工作台后所有人的首页，第 21.3.3.1 节，ADR-440、441）：问候 → 大输入框（有构建权限时 "对话 / 构建应用"）
 * → 待办大数字条 → 下一步建议 → 最近。示例只填入输入框，不直接发送。
 */
export function AiHome({ composer, onPick }: { composer: ReactNode; onPick: (text: string) => void }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const me = useMe()
  const ctx = useConsoleContext()
  const status = useAssistantStatus()
  const templates = useTemplates(ctx.canCreate)
  const [picked, setPicked] = useState<Mode | undefined>()
  const [focusBuild, setFocusBuild] = useState(false)
  const name = me.data?.displayName || me.data?.username
  const period = greetingPeriod(new Date().getHours())
  const profile = useAgentProfile()
  const agent = profile.data // 助理名字与头像（ADR-256）
  // 助理不可用时有构建权限的人直接停在 "构建应用"（ADR-440）
  const mode: Mode = ctx.canCreate ? (picked ?? (status.notice ? 'build' : 'chat')) : 'chat'
  const assistant = ctx.hasAssistant === true && !status.notice
  // 待办、下一步、最近按顺序出现，后到的只在下方展开（ADR-441，首屏布局偏移 < 0.05）
  const tiles = useTodoTiles()
  const next = useNextSteps({ aiConfigured: status.configured, statusPending: status.pending === true, assistant })
  const recent = useRecent()
  const reveal = homeReveal({ todo: tiles !== undefined, steps: next.settled })
  const onStep = (s: StepId) => {
    if (s === 'firstApp') {
      if (status.configured) {
        setPicked('build')
        setFocusBuild(true)
        window.scrollTo({ top: 0 })
      } else navigate('/templates')
    }
    if (s === 'tryAssistant') {
      setPicked('chat')
      onPick(t('assistantWorkbench.aiwork.suggest.todo').replace(/[：:]\s*$/, ''))
    }
  }
  return (
    <div
      data-zk="assistant-empty"
      className="zk-ai-home"
      style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[8] }}
    >
      <div style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[4] }}>
        <div
          style={{
            display: 'flex',
            flexDirection: 'column',
            gap: tokens.space[1],
            alignItems: 'center',
            textAlign: 'center',
          }}
        >
          {agent ? (
            <AgentAvatar avatar={agent.avatar} size={40} label={agent.effectiveName} />
          ) : profile.isPending ? (
            // 头像读到前先占位，读到后问候不被往下推
            <span data-zk="agent-avatar-slot" aria-hidden="true" style={{ width: 40, height: 40, flex: 'none' }} />
          ) : null}
          <h2
            data-zk="ai-greeting"
            style={{
              margin: 0,
              fontSize: tokens.font.size.xxl,
              lineHeight: px(tokens.font.lineHeight.xxl),
              fontWeight: tokens.font.weight.semibold,
              color: cssVar('color.text'),
              textWrap: 'balance',
            }}
          >
            {name
              ? t(`assistantWorkbench.aiwork.greeting.${period}`, { name })
              : t('assistantWorkbench.aiwork.greeting.anonymous')}
          </h2>
          <p data-zk="ai-agent-intro" style={{ margin: 0, color: cssVar('color.textSecondary') }}>
            {agent
              ? t('assistantPersona.intro', { name: agent.effectiveName })
              : t('assistantWorkbench.aiwork.subtitle')}
          </p>
        </div>
        {/* 能力集返回前也保留这一行高度，避免“对话 / 构建应用”切换条后到时把输入框推下 */}
        <div style={{ display: 'flex', justifyContent: 'center', height: 36 }}>
          {ctx.canCreate && (
            <Segmented<Mode>
              data-zk="home-mode"
              aria-label={t('aiHome.mode.label')}
              value={mode}
              onChange={(v) => {
                setPicked(v)
                setFocusBuild(v === 'build')
              }}
              options={[
                { value: 'chat', label: t('aiHome.mode.chat') },
                { value: 'build', label: t('aiHome.mode.build') },
              ]}
              style={{ alignSelf: 'center' }}
            />
          )}
        </div>
        {mode === 'build' ? (
          <QuickCreate
            ai={status.configured === true}
            templates={templates.data ?? []}
            configureHref={ctx.overview ? '/admin/models' : undefined}
            autoFocus={focusBuild}
          />
        ) : status.notice ? (
          <HomeNotice reason={status.notice} />
        ) : (
          composer
        )}
      </div>
      <TodoStripView tiles={tiles} />
      {reveal.steps && <NextStepsView steps={next.steps} onAction={onStep} />}
      {reveal.recent && <RecentView items={recent.items} apps={ctx.apps} />}
    </div>
  )
}
