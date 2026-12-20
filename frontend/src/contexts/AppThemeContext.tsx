import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useState, type ReactNode } from 'react'
import type { Coords } from '../lib/sun'
import {
  THEME_STORAGE_KEY,
  parseThemeSettings,
  resolveActiveTheme,
  type ActiveTheme,
  type ThemeSettings,
} from '../lib/theme/themeSettings'

interface AppThemeContextValue extends ActiveTheme {
  settings: ThemeSettings
  update: (patch: Partial<ThemeSettings>) => void
}

const AppThemeContext = createContext<AppThemeContextValue | null>(null)

function prefersDark(): boolean {
  try {
    return window.matchMedia('(prefers-color-scheme: dark)').matches
  } catch {
    return false
  }
}

function loadSettings(): ThemeSettings {
  let raw: string | null = null
  try {
    raw = localStorage.getItem(THEME_STORAGE_KEY)
  } catch {
    // storage unavailable: defaults
  }
  return parseThemeSettings(raw, prefersDark())
}

function roundCoords(c: Coords | null): Coords | null {
  return c ? { lat: Math.round(c.lat * 100) / 100, lon: Math.round(c.lon * 100) / 100 } : null
}

const RE_EVALUATE_MS = 60_000
const realClock = () => new Date()

// `now` is injectable so tests can drive the clock.
export function AppThemeProvider({ children, now = realClock }: { children: ReactNode; now?: () => Date }) {
  const [settings, setSettings] = useState<ThemeSettings>(loadSettings)
  const [active, setActive] = useState<ActiveTheme>(() => resolveActiveTheme(settings, now()))

  const update = useCallback((patch: Partial<ThemeSettings>) => {
    setSettings((prev) => {
      const next = { ...prev, ...patch, coords: roundCoords('coords' in patch ? (patch.coords ?? null) : prev.coords) }
      try {
        localStorage.setItem(THEME_STORAGE_KEY, JSON.stringify(next))
      } catch {
        // storage unavailable: keep in memory only
      }
      return next
    })
  }, [])

  // Re-evaluate when settings change, every minute, and when the tab returns.
  useEffect(() => {
    const evaluate = () => {
      const next = resolveActiveTheme(settings, now())
      setActive((cur) => (cur.theme === next.theme && cur.period === next.period ? cur : next))
    }
    evaluate()
    const id = window.setInterval(evaluate, RE_EVALUATE_MS)
    const onVisible = () => {
      if (document.visibilityState === 'visible') evaluate()
    }
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      window.clearInterval(id)
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [settings, now])

  useLayoutEffect(() => {
    document.documentElement.dataset.hfTheme = active.theme
  }, [active.theme])

  const value = useMemo(() => ({ settings, update, ...active }), [settings, update, active])
  return <AppThemeContext.Provider value={value}>{children}</AppThemeContext.Provider>
}

export function useAppTheme(): AppThemeContextValue {
  const ctx = useContext(AppThemeContext)
  if (!ctx) throw new Error('useAppTheme must be used within an AppThemeProvider')
  return ctx
}
