export type ThemeId = 'dark' | 'grey' | 'light' | 'pastel'

export const THEME_IDS: ThemeId[] = ['dark', 'grey', 'light', 'pastel']

export interface ThemeTokens {
  bg: string
  surface: string
  elevated: string
  border: string
  text: string
  text2: string
  muted: string
  accent: string
  blue: string
  red: string
  primary: string
  onPrimary: string
  chartIncome: string
  chartSurplus: string
  chartExpenses: string
  soft: string
  redSoft: string
  blueSoft: string
  grid: string
}

// Mirrors the html[data-hf-theme] blocks in styles/themes.css, which is what
// actually styles the app. These values are used for previews and tests.
export const THEMES: Record<ThemeId, ThemeTokens> = {
  dark: {
    bg: '#1a1b1e', surface: '#25282d', elevated: '#2c3038', border: '#373a40',
    text: '#ffffff', text2: '#adb5bd', muted: '#909aa3',
    accent: '#12b886', blue: '#4dabf7', red: '#ff6b6b',
    primary: '#12b886', onPrimary: '#0b1f18',
    chartIncome: '#12b886', chartSurplus: '#228be6', chartExpenses: '#fa5252',
    soft: 'rgba(18,184,134,.15)', redSoft: 'rgba(250,82,82,.15)', blueSoft: 'rgba(34,139,230,.18)',
    grid: 'rgba(255,255,255,.035)',
  },
  grey: {
    bg: '#2e3238', surface: '#383d45', elevated: '#424852', border: '#4f5661',
    text: '#f1f3f5', text2: '#c9ced4', muted: '#aeb5bd',
    accent: '#38d9a9', blue: '#74c0fc', red: '#ff8787',
    primary: '#20c997', onPrimary: '#0b1f18',
    chartIncome: '#12b886', chartSurplus: '#339af0', chartExpenses: '#fa5252',
    soft: 'rgba(56,217,169,.16)', redSoft: 'rgba(255,135,135,.16)', blueSoft: 'rgba(116,192,252,.18)',
    grid: 'rgba(255,255,255,.04)',
  },
  light: {
    bg: '#f4f5f7', surface: '#ffffff', elevated: '#f1f3f5', border: '#dee2e6',
    text: '#1a1b1e', text2: '#495057', muted: '#6c757d',
    accent: '#087f5b', blue: '#1971c2', red: '#c92a2a',
    primary: '#087f5b', onPrimary: '#ffffff',
    chartIncome: '#0ca678', chartSurplus: '#1c7ed6', chartExpenses: '#e03131',
    soft: '#e6fcf5', redSoft: '#fff5f5', blueSoft: '#e7f5ff',
    grid: 'rgba(0,0,0,.035)',
  },
  pastel: {
    bg: '#f7f2ea', surface: '#fffdf9', elevated: '#f3ece2', border: '#e6dccf',
    text: '#2d2a32', text2: '#5c5662', muted: '#736b78',
    accent: '#1f7a5c', blue: '#3a64a8', red: '#b83a35',
    primary: '#5cc79e', onPrimary: '#0f2a20',
    chartIncome: '#2a9d73', chartSurplus: '#4a7fc9', chartExpenses: '#d64f4a',
    soft: '#dff5ea', redSoft: '#fbe4e1', blueSoft: '#e2ecfa',
    grid: 'rgba(60,40,20,.04)',
  },
}

export const THEME_COLOR_SCHEME: Record<ThemeId, 'dark' | 'light'> = {
  dark: 'dark',
  grey: 'dark',
  light: 'light',
  pastel: 'light',
}

export function isThemeId(v: unknown): v is ThemeId {
  return typeof v === 'string' && (THEME_IDS as string[]).includes(v)
}
