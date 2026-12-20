import { describe, it, expect, vi } from 'vitest'
import { renderHook, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { useClosePeriod, useReopenPeriod } from './usePeriods'

vi.mock('../client', () => ({
  api: { post: vi.fn(() => Promise.resolve({})), get: vi.fn(), delete: vi.fn() },
}))

function setup() {
  const qc = new QueryClient({ defaultOptions: { mutations: { retry: false } } })
  const spy = vi.spyOn(qc, 'invalidateQueries')
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>{children}</QueryClientProvider>
  )
  return { spy, wrapper }
}

const invalidatedKeys = (spy: ReturnType<typeof setup>['spy']) =>
  spy.mock.calls.map((c) => JSON.stringify((c[0] as { queryKey: unknown[] }).queryKey))

describe('period close/reopen invalidation', () => {
  it('refreshes the years list after closing December', async () => {
    const { spy, wrapper } = setup()
    const { result } = renderHook(() => useClosePeriod(1, 2026, 12), { wrapper })
    result.current.mutate()
    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(invalidatedKeys(spy)).toContain(JSON.stringify(['years']))
  })

  it('refreshes the years list after reopening December', async () => {
    const { spy, wrapper } = setup()
    const { result } = renderHook(() => useReopenPeriod(1, 2026, 12), { wrapper })
    result.current.mutate()
    await waitFor(() => expect(result.current.isSuccess).toBe(true))
    expect(invalidatedKeys(spy)).toContain(JSON.stringify(['years']))
  })
})
