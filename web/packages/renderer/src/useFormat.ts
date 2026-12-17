import { getTimeZone } from '@zeokeel/api-client'
import { useTranslation } from '@zeokeel/i18n'
import type { FormatOptions } from './format.ts'

/** 按用户 locale 与时区格式化（第 12.7 节）。 */
export function useFormatOptions(): FormatOptions {
  const { t, i18n } = useTranslation()
  const timeZone = getTimeZone()
  return { locale: i18n.language, timeZone, yes: t('common.yes'), no: t('common.no') }
}
