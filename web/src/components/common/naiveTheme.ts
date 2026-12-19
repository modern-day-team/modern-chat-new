import {
  darkTheme,
  dateEnUS,
  dateZhCN,
  enUS,
  zhCN,
  type GlobalTheme,
  type GlobalThemeOverrides,
  type NDateLocale,
  type NLocale,
} from 'naive-ui'

import type { Lang } from '@/i18n'

export type NaiveScheme = 'light' | 'dark'

/** Naive UI 语言包（默认自带 enUS，中文显式传入） */
export function naiveLocale(lang: Lang): { locale: NLocale; dateLocale: NDateLocale } {
  return lang === 'en-US'
    ? { locale: enUS, dateLocale: dateEnUS }
    : { locale: zhCN, dateLocale: dateZhCN }
}

export function naiveTheme(scheme: NaiveScheme): GlobalTheme | null {
  return scheme === 'dark' ? darkTheme : null
}

/**
 * Naive UI 主题覆盖：色值与 assets/tokens.css 的 --td-* 令牌同源。
 * 只覆盖通用令牌，组件差异靠自身 CSS-in-JS 计算；亮/暗两套分别对齐 TDesign 原色板。
 */
const lightCommon: GlobalThemeOverrides['common'] = {
  primaryColor: '#0052d9',
  primaryColorHover: '#366ef4',
  primaryColorPressed: '#003cab',
  primaryColorSuppl: '#366ef4',
  infoColor: '#0052d9',
  infoColorHover: '#366ef4',
  infoColorPressed: '#003cab',
  successColor: '#2ba471',
  successColorHover: '#56c08d',
  successColorPressed: '#008858',
  warningColor: '#e37318',
  warningColorHover: '#fa9550',
  warningColorPressed: '#be5a00',
  errorColor: '#d54941',
  errorColorHover: '#f6685d',
  errorColorPressed: '#ad352f',
  textColorBase: 'rgba(0, 0, 0, 0.9)',
  textColor1: 'rgba(0, 0, 0, 0.9)',
  textColor2: 'rgba(0, 0, 0, 0.6)',
  textColor3: 'rgba(0, 0, 0, 0.4)',
  textColorDisabled: 'rgba(0, 0, 0, 0.26)',
  placeholderColor: 'rgba(0, 0, 0, 0.4)',
  placeholderColorDisabled: 'rgba(0, 0, 0, 0.26)',
  borderColor: '#ddd',
  dividerColor: '#e8e8e8',
  bodyColor: '#eee',
  cardColor: '#ffffff',
  modalColor: '#ffffff',
  popoverColor: '#ffffff',
  tableColor: '#ffffff',
  tableHeaderColor: '#f3f3f3',
  tableColorHover: '#f3f3f3',
  inputColor: '#ffffff',
  inputColorDisabled: '#f3f3f3',
  hoverColor: '#f3f3f3',
  pressedColor: '#e8e8e8',
}

const darkCommon: GlobalThemeOverrides['common'] = {
  primaryColor: '#4582e6',
  primaryColorHover: '#2667d4',
  primaryColorPressed: '#699ef5',
  primaryColorSuppl: '#2667d4',
  infoColor: '#4582e6',
  infoColorHover: '#2667d4',
  infoColorPressed: '#699ef5',
  successColor: '#2ba471',
  successColorHover: '#56c08d',
  successColorPressed: '#008858',
  warningColor: '#e37318',
  warningColorHover: '#fa9550',
  warningColorPressed: '#be5a00',
  errorColor: '#d54941',
  errorColorHover: '#f6685d',
  errorColorPressed: '#ad352f',
  textColorBase: 'rgba(255, 255, 255, 0.9)',
  textColor1: 'rgba(255, 255, 255, 0.9)',
  textColor2: 'rgba(255, 255, 255, 0.55)',
  textColor3: 'rgba(255, 255, 255, 0.35)',
  textColorDisabled: 'rgba(255, 255, 255, 0.22)',
  placeholderColor: 'rgba(255, 255, 255, 0.35)',
  placeholderColorDisabled: 'rgba(255, 255, 255, 0.22)',
  borderColor: '#5e5e5e',
  dividerColor: '#393939',
  bodyColor: '#181818',
  cardColor: '#242424',
  modalColor: '#242424',
  popoverColor: '#242424',
  tableColor: '#242424',
  tableHeaderColor: '#2c2c2c',
  tableColorHover: '#2c2c2c',
  inputColor: '#242424',
  inputColorDisabled: '#2c2c2c',
  hoverColor: '#2c2c2c',
  pressedColor: '#4b4b4b',
}

const sharedCommon: GlobalThemeOverrides['common'] = {
  borderRadius: '10px',
  borderRadiusSmall: '6px',
  fontFamily: "'PingFang SC', 'Microsoft YaHei', 'Helvetica Neue', Arial, sans-serif",
  fontWeightStrong: '600',
  fontSize: '13px',
  fontSizeMini: '11px',
  fontSizeTiny: '11px',
  fontSizeSmall: '12px',
  fontSizeMedium: '13px',
  fontSizeLarge: '14px',
  fontSizeHuge: '16px',
}

const LIGHT_OVERRIDES: GlobalThemeOverrides = {
  common: { ...sharedCommon, ...lightCommon },
}

const DARK_OVERRIDES: GlobalThemeOverrides = {
  common: { ...sharedCommon, ...darkCommon },
}

export function naiveThemeOverrides(scheme: NaiveScheme): GlobalThemeOverrides {
  return scheme === 'dark' ? DARK_OVERRIDES : LIGHT_OVERRIDES
}
