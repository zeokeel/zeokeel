// 对话中的「已记住 / 已更新记忆」轻提示（ADR-258、344）：助理保存记忆不弹审批卡，员工在这里一键撤销或去管理。
// 已记住 → 撤销 = 删除这条；已更新 → 撤销 = 恢复为原来的内容。

import { CheckOutlined } from '@ant-design/icons'
import { useQueryClient } from '@tanstack/react-query'
import {
  AGENT_MEMORY_KEY,
  AGENT_PROFILE_KEY,
  ApiError,
  deleteAgentMemory,
  updateAgentMemory,
} from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { cssVar, errorText, px, tokens } from '@zeokeel/ui'
import { App, Button } from 'antd'
import { useState } from 'react'
import { Link } from 'react-router'
import { idem } from '../../shared/useAction.ts'
import { MEMORY_PAGE_PATH } from './persona.ts'
import type { ChatEntry } from './personalAssistant.ts'

export function MemorySavedNote({ entry, onNavigate }: { entry: ChatEntry; onNavigate?: () => void }) {
  const { t } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { message } = App.useApp()
  const [busy, setBusy] = useState(false)
  const [undone, setUndone] = useState(false)
  const mem = entry.memory
  if (mem?.op !== 'saved' && mem?.op !== 'updated') return null
  const updated = mem.op === 'updated' && !!mem.previous
  const undo = async () => {
    setBusy(true)
    try {
      if (updated) await updateAgentMemory(client, { id: mem.id, content: mem.previous ?? '' }, idem())
      else await deleteAgentMemory(client, mem.id, idem())
      setUndone(true)
    } catch (e) {
      // 已经删除过（例如在记忆页删了）也算撤销成功
      if (e instanceof ApiError && e.code === 'not_found') setUndone(true)
      else void message.error(errorText(t, e))
    } finally {
      setBusy(false)
      void qc.invalidateQueries({ queryKey: AGENT_MEMORY_KEY })
      void qc.invalidateQueries({ queryKey: AGENT_PROFILE_KEY })
    }
  }
  return (
    <div
      data-zk="chat-memory-saved"
      data-state={undone ? 'undone' : updated ? 'updated' : 'saved'}
      style={{
        alignSelf: 'flex-start',
        display: 'flex',
        alignItems: 'center',
        flexWrap: 'wrap',
        gap: tokens.space[2],
        padding: `${px(tokens.space[1])} ${px(tokens.space[3])}`,
        borderRadius: tokens.radius.control,
        background: cssVar('color.fillHover'),
        fontSize: tokens.font.size.base,
        color: cssVar('color.textSecondary'),
        maxWidth: '100%',
      }}
    >
      {undone ? (
        <span>{t(updated ? 'assistantPersona.chip.restored' : 'assistantPersona.chip.undone')}</span>
      ) : (
        <>
          <CheckOutlined aria-hidden="true" style={{ color: cssVar('color.success') }} />
          <span style={{ color: cssVar('color.text'), overflowWrap: 'anywhere' }}>
            {t(updated ? 'assistantPersona.chip.updated' : 'assistantPersona.chip.saved', {
              content: mem.content ?? '',
            })}
          </span>
          {updated && (
            <span style={{ fontSize: tokens.font.size.xs, overflowWrap: 'anywhere' }}>
              {t('assistantPersona.chip.previous', { content: mem.previous })}
            </span>
          )}
          <Button size="small" type="link" data-action="chat-memory-undo" loading={busy} onClick={() => void undo()}>
            {t('assistantPersona.chip.undo')}
          </Button>
        </>
      )}
      <Link to={MEMORY_PAGE_PATH} onClick={onNavigate} data-action="chat-memory-view">
        {t('assistantPersona.chip.manage')}
      </Link>
    </div>
  )
}
