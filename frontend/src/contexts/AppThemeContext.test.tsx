import { act, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { AppThemeProvider, useAppTheme } from './AppThemeContext'

function Probe() {
  const { theme, period, update } = useAppTheme()
  return (
    <button onClick={() => update({ mode: 'time', day: 'pastel', night: 'grey' })}>
      {theme}|{String(period)}
    </button>
  )
}

describe('AppThemeProvider', () => {
  beforeEach(() => {
    localStorage.clear()
    delete document.documentElement.dataset.hfTheme
  })

  it('defaults to a fixed theme and sets data-hf-theme', () => {
    render(<AppThemeProvider now={() => new Date(2026, 0, 1, 12)}><Probe /></AppThemeProvider>)
    expect(document.documentElement.dataset.hfTheme).toBe('light') // jsdom: no prefers-color-scheme: dark
    expect(screen.getByRole('button').textContent).toBe('light|null')
  })

  it('switches theme as the injected clock passes the boundary and persists settings', () => {
    vi.useFakeTimers()
    let clock = new Date(2026, 0, 1, 12)
    render(<AppThemeProvider now={() => clock}><Probe /></AppThemeProvider>)
    act(() => screen.getByRole('button').click())
    expect(screen.getByRole('button').textContent).toBe('pastel|day')
    expect(JSON.parse(localStorage.getItem('theme-settings')!).mode).toBe('time')

    clock = new Date(2026, 0, 1, 21)
    act(() => { vi.advanceTimersByTime(60_000) })
    expect(screen.getByRole('button').textContent).toBe('grey|evening')
    expect(document.documentElement.dataset.hfTheme).toBe('grey')
    vi.useRealTimers()
  })

  it('ignores corrupt storage', () => {
    localStorage.setItem('theme-settings', '{{{')
    render(<AppThemeProvider now={() => new Date(2026, 0, 1, 12)}><Probe /></AppThemeProvider>)
    expect(screen.getByRole('button').textContent).toBe('light|null')
  })
})
