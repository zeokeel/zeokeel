import { useTranslation } from '@zeokeel/i18n'
import { useEffect } from 'react'
import { useLocation } from 'react-router'
import { features } from '../features/index.ts'
import { documentTitle, pageTitleKey } from './pageTitle.ts'

/** 浏览器标签名随页面变化："<页面> · <品牌名>"（品牌名为 shell.product）；应用站点由站点自己设置。 */
export function DocumentTitle() {
  const { t } = useTranslation()
  const { pathname } = useLocation()
  const key = pageTitleKey(pathname, features.nav)
  useEffect(() => {
    if (key === null) return
    document.title = documentTitle(key ? t(key) : undefined, t('shell.product'))
  }, [key, t])
  return null
}
