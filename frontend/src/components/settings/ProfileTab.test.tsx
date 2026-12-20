import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, cleanup, fireEvent, within } from '@testing-library/react'
import { MantineProvider } from '@mantine/core'
import ProfileTab from './ProfileTab'
import { AppThemeProvider } from '../../contexts/AppThemeContext'
import { ChartPaletteProvider } from '../../contexts/ChartPaletteContext'

vi.mock('react-i18next', () => ({
  initReactI18next: { type: '3rdParty', init: () => {} },
  useTranslation: () => ({ t: (key: string) => key }),
}))
vi.mock('../../api/hooks/useMe', () => ({ useMe: () => ({ data: { displayName: 'Test', role: 'user', avatarUrl: null } }) }))
vi.mock('../../api/hooks/useUsers', () => ({
  useUpdateMe: () => ({ mutate: vi.fn(), isPending: false }),
  useUploadAvatar: () => ({ mutate: vi.fn(), isPending: false }),
}))

function renderTab() {
  return render(
    <MantineProvider>
      <AppThemeProvider now={() => new Date(2026, 5, 21, 12)}>
        <ChartPaletteProvider>
          <ProfileTab />
        </ChartPaletteProvider>
      </AppThemeProvider>
    </MantineProvider>,
  )
}

describe('ProfileTab theme settings', () => {
  beforeEach(() => {
    localStorage.clear()
    window.matchMedia = window.matchMedia ?? (((q: string) => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {} })) as never)
  })
  afterEach(cleanup)

  it('shows one radio row in fixed mode and selects a theme', () => {
    renderTab()
    const group = screen.getByRole('radiogroup', { name: 'theme.fixedTheme' })
    const radios = within(group).getAllByRole('radio')
    expect(radios).toHaveLength(4)
    fireEvent.click(within(group).getByRole('radio', { name: /theme\.name_pastel/ }))
    expect(document.documentElement.dataset.hfTheme).toBe('pastel')
    expect(JSON.parse(localStorage.getItem('theme-settings')!).fixed).toBe('pastel')
  })

  it('shows day and evening rows plus time inputs in time mode', () => {
    renderTab()
    fireEvent.click(screen.getByLabelText('theme.mode_time'))
    expect(screen.getByRole('radiogroup', { name: 'theme.dayTheme' })).toBeTruthy()
    expect(screen.getByRole('radiogroup', { name: 'theme.eveningTheme' })).toBeTruthy()
    expect(screen.getByLabelText('theme.dayFrom')).toBeTruthy()
  })

  it('does not ask for geolocation until the checkbox is ticked, and unticks on denial', () => {
    const getCurrentPosition = vi.fn((_ok: unknown, fail: (e: unknown) => void) =>
      fail({ code: 1, PERMISSION_DENIED: 1 }),
    )
    Object.defineProperty(navigator, 'geolocation', { value: { getCurrentPosition }, configurable: true })
    renderTab()
    fireEvent.click(screen.getByLabelText('theme.mode_sun'))
    expect(getCurrentPosition).not.toHaveBeenCalled()
    const box = screen.getByLabelText('theme.useLocation') as HTMLInputElement
    fireEvent.click(box)
    expect(getCurrentPosition).toHaveBeenCalledTimes(1)
    expect(box.checked).toBe(false)
    expect(screen.getByRole('alert').textContent).toBe('theme.locationDenied')
  })
})
