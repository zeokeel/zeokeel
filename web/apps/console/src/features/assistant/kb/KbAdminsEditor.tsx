// 知识库管理员名单编辑（第 22.1 节）：搜索员工添加，逐个移除。

import { CloseOutlined, UserOutlined } from '@ant-design/icons'
import type { KbPerson } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { cssVar, px, tokens } from '@zeokeel/ui'
import { Button } from 'antd'
import { useState } from 'react'
import { UserSearchSelect } from '../../../shared/pickers.tsx'

export function KbAdminsEditor({
  value,
  onChange,
  disabled,
}: {
  value: KbPerson[]
  onChange: (v: KbPerson[]) => void
  disabled?: boolean
}) {
  const { t } = useTranslation()
  // 选中一人后重建选择框，清空输入（加入名单后不再显示在框里）
  const [round, setRound] = useState(0)
  return (
    <div data-zk="kb-admins-editor" style={{ display: 'flex', flexDirection: 'column', gap: tokens.space[2] }}>
      {value.length > 0 && (
        <ul
          style={{ listStyle: 'none', margin: 0, padding: 0, display: 'flex', flexWrap: 'wrap', gap: tokens.space[2] }}
        >
          {value.map((p) => (
            <li
              key={p.id}
              data-zk="kb-admin"
              style={{
                display: 'inline-flex',
                alignItems: 'center',
                gap: tokens.space[1],
                padding: `${px(2)} ${px(tokens.space[2])}`,
                borderRadius: 999,
                background: cssVar('color.fillHover'),
              }}
            >
              <UserOutlined aria-hidden />
              {p.name || p.id}
              {!disabled && (
                <Button
                  type="text"
                  size="small"
                  aria-label={t('knowledgeBase.settings.remove')}
                  icon={<CloseOutlined />}
                  onClick={() => onChange(value.filter((x) => x.id !== p.id))}
                />
              )}
            </li>
          ))}
        </ul>
      )}
      {!disabled && (
        <UserSearchSelect
          key={round}
          aria-label={t('knowledgeBase.form.admins')}
          placeholder={t('knowledgeBase.form.adminsPlaceholder')}
          value={null}
          onChange={(id, label) => {
            setRound((r) => r + 1)
            if (id && !value.some((x) => x.id === id)) onChange([...value, { id, name: label ?? '' }])
          }}
        />
      )}
    </div>
  )
}
