import { useQueryClient } from '@tanstack/react-query'
import type { UiPreferences } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import { useApiClient } from '@zeokeel/renderer'
import { errorText, PageHeader, tokens } from '@zeokeel/ui'
import { Alert, Button, Card, Form, InputNumber, Select, Skeleton, Typography } from 'antd'
import { Link } from 'react-router'
import { normalizePreferences, PREFERENCES_KEY, usePreferences } from '../../shared/preferences.ts'
import { useAction } from '../../shared/useAction.ts'
import { useConsoleContext } from '../../shell/useConsole.ts'
import { preferenceChanges, preferenceFormValues, preferencesToSave } from './preferences.ts'

/** /me/preferences：界面偏好（语言、密度、每页条数；platform.ui.preferences.get / set）。主题与背景在外观设置里。 */
export function PreferencesPage() {
  const { t, i18n } = useTranslation()
  const client = useApiClient()
  const qc = useQueryClient()
  const { busy, run, message } = useAction()
  const q = usePreferences()
  const ctx = useConsoleContext()
  if (q.error) return <Alert type="error" showIcon title={errorText(t, q.error)} />
  if (!q.data) return <Skeleton active />
  const current = q.data
  const save = (v: UiPreferences) =>
    void run(async () => {
      const next = normalizePreferences(preferencesToSave(current, v))
      for (const change of preferenceChanges(current, next)) {
        await client.call('platform.ui.preferences.set', { ...change })
      }
      qc.setQueryData(PREFERENCES_KEY, next)
      if (next.locale && next.locale !== i18n.language) await i18n.changeLanguage(next.locale)
      void message.success(t('ops.saved'))
    })
  return (
    <>
      <PageHeader title={t('me.preferences')} />
      <Card>
        {/* 主题与外观设置统一在 /me/appearance（第八轮审计：这里不再重复一个主题下拉） */}
        <Typography.Paragraph type="secondary" style={{ marginBottom: tokens.space[5] }} data-zk="pref-appearance-hint">
          {t('prefs.themeInAppearance')}{' '}
          <Link to="/me/appearance" data-action="pref-open-appearance">
            {t('prefs.appearanceLink')}
          </Link>
        </Typography.Paragraph>
        <Form
          layout="vertical"
          style={{ maxWidth: 400 }}
          initialValues={preferenceFormValues(current, i18n.language)}
          onFinish={save}
        >
          <Form.Item name="locale" label={t('prefs.locale')}>
            <Select options={['zh-CN', 'en-US'].map((x) => ({ value: x, label: t(`prefs.locales.${x}`) }))} />
          </Form.Item>
          <Form.Item name="density" label={t('prefs.density')}>
            <Select options={['comfortable', 'compact'].map((x) => ({ value: x, label: t(`prefs.densities.${x}`) }))} />
          </Form.Item>
          <Form.Item name="pageSize" label={t('prefs.pageSize')}>
            <InputNumber
              min={10}
              max={200}
              precision={0}
              placeholder={t('prefs.pageSizeDefault', { defaultValue: '默认 20' })}
            />
          </Form.Item>
          <Button type="primary" htmlType="submit" loading={busy}>
            {t('common.save')}
          </Button>
        </Form>
        {ctx.hasAssistant && current['assistant.onboarding'] === 'done' && (
          // 重新显示员工新手引导（ADR-261）：删除偏好键，下次打开 AI 工作台时再出现
          <div style={{ marginTop: tokens.space[6] }} data-zk="pref-onboarding">
            <Typography.Paragraph type="secondary" style={{ marginBottom: tokens.space[2] }}>
              {t('aiOnboarding.reshowHint')}
            </Typography.Paragraph>
            <Button
              data-action="pref-onboarding-reshow"
              onClick={() =>
                void run(async () => {
                  await client.call('platform.ui.preferences.set', { key: 'assistant.onboarding', value: null })
                  const next = { ...current }
                  delete next['assistant.onboarding']
                  qc.setQueryData(PREFERENCES_KEY, next)
                  void message.success(t('aiOnboarding.reshowDone'))
                })
              }
            >
              {t('aiOnboarding.reshow')}
            </Button>
          </div>
        )}
      </Card>
    </>
  )
}
