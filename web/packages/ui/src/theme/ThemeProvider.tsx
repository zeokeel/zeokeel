import { App as AntApp, ConfigProvider, type ConfigProviderProps } from 'antd'
import { type CSSProperties, createContext, type ReactNode, useContext, useEffect, useMemo } from 'react'
import { DefaultEmpty } from '../components/DefaultEmpty.tsx'
import { antdTheme, type BrandingTheme, type ThemeOptions } from './antdTheme.ts'
import { componentCss } from './componentCss.ts'
import { cssVarsText } from './cssVars.ts'
import { glassCss } from './glass.ts'
import { installGlassRuntime } from './glassRuntime.ts'
import { globalCss } from './globalCss.ts'
import { type ColorScheme, themeTokens } from './tokens.ts'

/** 中文按钮不在两字之间插入空格（"提交" 而非 "提 交"）。 */
const BUTTON = { autoInsertSpace: false } as const

/** 当前明暗方案（ZkBrandScope 等嵌套主题沿用外层）。 */
const SchemeContext = createContext<ColorScheme>('light')

/** 当前明暗方案。 */
export function useColorScheme(): ColorScheme {
  return useContext(SchemeContext)
}

/** antd 组件（表格、列表、下拉等）未自定义空状态时：区块级空状态，不用 antd 默认插画（ADR-131）。 */
const renderEmpty = (componentName?: string) => <DefaultEmpty componentName={componentName} />

export interface ZkThemeProviderProps extends ThemeOptions {
  children: ReactNode
  /** 应用站点的 branding（只使用 primaryColor）；控制台不传。 */
  branding?: BrandingTheme | null
  /** antd 语言包（ConfigProvider.locale）。 */
  locale?: ConfigProviderProps['locale']
  /** 是否同时提供 antd <App>（message / modal 上下文），默认 true。 */
  withApp?: boolean
  /** 明暗方案，默认浅色（暗色见 ADR-129）。 */
  scheme?: ColorScheme
}

/**
 * 设计系统根组件：antd ConfigProvider（antdTheme）+ CSS 变量（--zk-*）+ 全局基础样式。
 * 控制台与应用站点的根布局都包一层；嵌套使用时（如外观页的实时预览）只覆盖主色。
 */
export function ZkThemeProvider({
  children,
  branding,
  locale,
  density,
  withApp = true,
  scheme = 'light',
}: ZkThemeProviderProps) {
  const t = themeTokens(scheme)
  const theme = useMemo(() => antdTheme(t, branding, { density }), [t, branding, density])
  const vars = useMemo(() => cssVarsText(t, branding), [t, branding])
  const base = useMemo(() => globalCss(t) + componentCss(t) + glassCss(t), [t])
  // 液态玻璃运行时（性能分档、边缘透镜、指针光、按压、焦点光感；幂等，ADR-478）
  useEffect(() => {
    installGlassRuntime()
  }, [])
  return (
    <SchemeContext.Provider value={scheme}>
      <ConfigProvider theme={theme} button={BUTTON} renderEmpty={renderEmpty} {...(locale ? { locale } : {})}>
        <style data-zk="vars" data-zk-scheme={scheme}>
          {vars}
        </style>
        <style data-zk="base">{base}</style>
        {withApp ? <AntApp component={false}>{children}</AntApp> : children}
      </ConfigProvider>
    </SchemeContext.Provider>
  )
}

export interface ZkBrandScopeProps {
  children: ReactNode
  branding?: BrandingTheme | null
  density?: ThemeOptions['density']
}

/** 局部主色范围（例如外观设置的实时预览）：只覆盖其子树的 antd 主题与 --zk-color-primary。 */
export function ZkBrandScope({ children, branding, density }: ZkBrandScopeProps) {
  const t = themeTokens(useColorScheme())
  const theme = useMemo(() => antdTheme(t, branding, { density }), [t, branding, density])
  const primary = cssVarsText(t, branding).match(/--zk-color-primary:([^;]+);/)?.[1]
  return (
    <ConfigProvider theme={theme} button={BUTTON}>
      <div style={primary ? ({ '--zk-color-primary': primary } as CSSProperties) : undefined}>{children}</div>
    </ConfigProvider>
  )
}
