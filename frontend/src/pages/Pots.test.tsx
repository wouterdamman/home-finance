import { describe, it, expect, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { MantineProvider } from '@mantine/core'
import Pots from './Pots'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string) => k, i18n: { language: 'nl' } }),
}))

vi.mock('../api/hooks/useSettings', () => ({
  usePotBalances: () => ({
    isLoading: false,
    error: null,
    data: [
      { potId: 1, name: 'Noodbuffer', kind: 'normal', balanceCents: 100000, targetCents: null, targetDate: null },
      { potId: 2, name: 'Doorlopen', kind: 'carryover', balanceCents: 0, targetCents: null, targetDate: null },
    ],
  }),
}))

describe('Pots page', () => {
  it('shows savings pots but not the carryover pot', () => {
    window.matchMedia = window.matchMedia || ((q: string) => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, onchange: null, dispatchEvent: () => false }) as unknown as MediaQueryList)
    render(<MantineProvider><MemoryRouter><Pots /></MemoryRouter></MantineProvider>)
    expect(screen.getByText('Noodbuffer')).toBeTruthy()
    expect(screen.queryByText('Doorlopen')).toBeNull()
  })
})
