import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { notifications } from '@mantine/notifications'
import { api } from '../client'
import i18n from '../../i18n/index'
import { invalidatePeriodAggregates, invalidatePotLedgerQueries, invalidateSavingsLedgerQueries } from '../../lib/queryInvalidation'
import type {
  Period,
  MonthOverview,
  YearSummary,
  ImportReport,
  CategoryTotals,
  YearTrend,
  TrendsMonthlyTotal,
  TrendsIncomeSources,
  TrendsPotBalances,
  TrendsDescription,
} from '../types'

export function usePeriods(year: number) {
  return useQuery<Period[]>({
    queryKey: ['periods', year],
    queryFn: () => api.get<Period[]>(`/api/periods?year=${year}`),
  })
}

export function useYearSummary(year: number) {
  return useQuery<YearSummary>({
    queryKey: ['year-summary', year],
    queryFn: () => api.get<YearSummary>(`/api/years/${year}/summary`),
  })
}

export function useTrendsCategoryTotals() {
  return useQuery<CategoryTotals>({
    queryKey: ['trends-category-totals'],
    queryFn: () => api.get<CategoryTotals>('/api/trends/category-totals'),
  })
}

export function useTrendsYears() {
  return useQuery<YearTrend[]>({
    queryKey: ['trends-years'],
    queryFn: () => api.get<YearTrend[]>('/api/trends/years'),
  })
}

export function useTrendsMonthlyTotals() {
  return useQuery<TrendsMonthlyTotal[]>({
    queryKey: ['trends-monthly-totals'],
    queryFn: () => api.get<TrendsMonthlyTotal[]>('/api/trends/monthly-totals'),
  })
}

export function useTrendsIncomeSources() {
  return useQuery<TrendsIncomeSources>({
    queryKey: ['trends-income-sources'],
    queryFn: () => api.get<TrendsIncomeSources>('/api/trends/income-sources'),
  })
}

export function useTrendsPotBalances() {
  return useQuery<TrendsPotBalances>({
    queryKey: ['trends-pot-balances'],
    queryFn: () => api.get<TrendsPotBalances>('/api/trends/pot-balances'),
  })
}

export interface TrendsDescriptionsParams {
  categoryId?: number
  sourceId?: number
  excludeCategoryIds?: number[]
  limit?: number
}

export function useTrendsDescriptions(params: TrendsDescriptionsParams = {}) {
  return useQuery<TrendsDescription[]>({
    queryKey: ['trends-descriptions', params],
    queryFn: () => {
      const search = new URLSearchParams()
      if (params.categoryId != null) search.set('categoryId', String(params.categoryId))
      if (params.sourceId != null) search.set('sourceId', String(params.sourceId))
      if (params.excludeCategoryIds?.length) search.set('excludeCategoryIds', params.excludeCategoryIds.join(','))
      if (params.limit != null) search.set('limit', String(params.limit))
      const qs = search.toString()
      return api.get<TrendsDescription[]>(`/api/trends/descriptions${qs ? `?${qs}` : ''}`)
    },
  })
}

export function useYears() {
  return useQuery<number[]>({
    queryKey: ['years'],
    queryFn: () => api.get<number[]>('/api/years'),
  })
}

export function useCreateYear() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (year: number) => api.post('/api/years', { year }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['years'] })
      notifications.show({ color: 'green', message: i18n.t('common.saved') })
    },
  })
}

export function useMonthOverview(periodId: number | undefined) {
  return useQuery<MonthOverview>({
    queryKey: ['period', periodId, 'overview'],
    queryFn: () => api.get<MonthOverview>(`/api/periods/${periodId}/overview`),
    enabled: periodId != null,
  })
}

interface SavingsWithdrawalCommon {
  amountCents: number
  description: string
  entryDate: string
}

export type CreateSavingsWithdrawalInput =
  | ({ potId: number } & SavingsWithdrawalCommon)
  | ({ kidId: number; owner: 'ours' | 'theirs' } & SavingsWithdrawalCommon)

export function useCreateSavingsWithdrawal(periodId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: CreateSavingsWithdrawalInput) =>
      api.post(`/api/periods/${periodId}/savings-withdrawals`, body),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['period', periodId] })
      qc.invalidateQueries({ queryKey: ['periods'] })
      qc.invalidateQueries({ queryKey: ['year-summary'] })
      invalidatePeriodAggregates(qc)
      invalidateSavingsLedgerQueries(qc)
    },
  })
}

export type CreateSavingsDepositInput = (
  | CreateSavingsWithdrawalInput
  | ({ external: string } & SavingsWithdrawalCommon)
) & {
  status: 'expected' | 'paid'
  repeats: boolean
}

export function useCreateSavingsDeposit(periodId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: CreateSavingsDepositInput) =>
      api.post(`/api/periods/${periodId}/savings-deposits`, body),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['period', periodId] })
      qc.invalidateQueries({ queryKey: ['periods'] })
      qc.invalidateQueries({ queryKey: ['year-summary'] })
      qc.invalidateQueries({ queryKey: ['transactions', periodId] })
      // The first deposit may create the savings category.
      qc.invalidateQueries({ queryKey: ['categories'] })
      invalidatePeriodAggregates(qc)
      invalidateSavingsLedgerQueries(qc)
    },
  })
}

export function useCreatePeriod() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: { year: number; month: number; copyFromPeriodId?: number }) =>
      api.post<Period>('/api/periods', body),
    onSuccess: (_, vars) => {
      qc.invalidateQueries({ queryKey: ['periods', vars.year] })
      qc.invalidateQueries({ queryKey: ['year-summary', vars.year] })
    },
  })
}

// Closing/reopening a December period can create or remove a carryover
// entry in next January's period, so the following year's summary needs
// invalidating too (not just the current one).
function yearsTouchedByPeriodMutation(year: number, month: number): number[] {
  return month === 12 ? [year, year + 1] : [year]
}

export function useClosePeriod(periodId: number, year: number, month: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () => api.post(`/api/periods/${periodId}/close`),
    onSuccess: () => {
      // Every period, not just this one: the close writes a carryover line (and
      // for a new month the whole template) into the next month's overview.
      qc.invalidateQueries({ queryKey: ['period'] })
      for (const y of yearsTouchedByPeriodMutation(year, month)) {
        qc.invalidateQueries({ queryKey: ['year-summary', y] })
      }
      qc.invalidateQueries({ queryKey: ['pots'] })
      // Closing December creates the next year (and reopening may drop it); the sidebar reads this.
      qc.invalidateQueries({ queryKey: ['years'] })
      invalidatePotLedgerQueries(qc)
      invalidatePeriodAggregates(qc)
    },
  })
}

export function useDeletePeriod(periodId: number, year: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () => api.delete(`/api/periods/${periodId}`),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['year-summary', year] })
      qc.invalidateQueries({ queryKey: ['periods', year] })
      // Deleting a month removes its linked deposits and booked withdrawals from pot and kid ledgers.
      invalidateSavingsLedgerQueries(qc)
      invalidatePeriodAggregates(qc)
    },
  })
}

export function useCreateBudgetLine(periodId: number, year: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: { categoryId: number; amountCents: number; tracksTransactions: boolean; sortOrder: number; status?: 'expected' | 'paid' }) =>
      api.post(`/api/periods/${periodId}/budget-lines`, body),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['period', periodId, 'overview'] })
      qc.invalidateQueries({ queryKey: ['year-summary', year] })
      invalidatePeriodAggregates(qc)
    },
  })
}

export function useUpdateBudgetLine(periodId: number, year: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...body }: { id: number; label: string | null; amountCents: number; tracksTransactions: boolean; sortOrder: number; status?: 'expected' | 'paid' }) =>
      api.put(`/api/budget-lines/${id}`, body),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['period', periodId, 'overview'] })
      qc.invalidateQueries({ queryKey: ['year-summary', year] })
      invalidatePeriodAggregates(qc)
    },
  })
}

export function useDeleteBudgetLine(periodId: number, year: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.delete(`/api/budget-lines/${id}`),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['period', periodId, 'overview'] })
      qc.invalidateQueries({ queryKey: ['year-summary', year] })
      invalidatePeriodAggregates(qc)
    },
  })
}

export function useLockYear(year: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () => api.post(`/api/years/${year}/lock`),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['year-summary', year] }),
  })
}

export function useUnlockYear(year: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () => api.post(`/api/years/${year}/unlock`),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['year-summary', year] }),
  })
}

export function useReopenPeriod(periodId: number, year: number, month: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () => api.post(`/api/periods/${periodId}/reopen`),
    onSuccess: () => {
      // Every period: reopening takes the carryover line back out of the next month.
      qc.invalidateQueries({ queryKey: ['period'] })
      for (const y of yearsTouchedByPeriodMutation(year, month)) {
        qc.invalidateQueries({ queryKey: ['year-summary', y] })
      }
      qc.invalidateQueries({ queryKey: ['pots'] })
      // Closing December creates the next year (and reopening may drop it); the sidebar reads this.
      qc.invalidateQueries({ queryKey: ['years'] })
      invalidatePotLedgerQueries(qc)
      invalidatePeriodAggregates(qc)
    },
  })
}

export interface ImportXLSXInput {
  file: File
  year: number
  wipe: boolean
  resetMaster: boolean
  closeThrough: number
}

export function useImportXLSX() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (input: ImportXLSXInput) => {
      const form = new FormData()
      form.append('file', input.file)
      form.append('year', String(input.year))
      form.append('wipe', String(input.wipe))
      form.append('resetMaster', String(input.resetMaster))
      form.append('closeThrough', String(input.closeThrough))
      return api.postForm<ImportReport>('/api/import/xlsx', form)
    },
    onSuccess: (_, vars) => {
      qc.invalidateQueries({ queryKey: ['years'] })
      qc.invalidateQueries({ queryKey: ['periods', vars.year] })
      // Every year: the imported year's carryover lands in the next year, and
      // each later year's dashboard shows pot balances that include this one.
      qc.invalidateQueries({ queryKey: ['year-summary'] })
      qc.invalidateQueries({ queryKey: ['categories'] })
      qc.invalidateQueries({ queryKey: ['income-sources'] })
      qc.invalidateQueries({ queryKey: ['pots'] })
      qc.invalidateQueries({ queryKey: ['kids'] })
      // An import rewrites whole months: every cached month page and
      // transaction list of that year is out of date.
      qc.invalidateQueries({ queryKey: ['period'] })
      qc.invalidateQueries({ queryKey: ['transactions'] })
      qc.invalidateQueries({ queryKey: ['income-transactions'] })
      invalidateSavingsLedgerQueries(qc)
      invalidatePeriodAggregates(qc)
    },
  })
}
