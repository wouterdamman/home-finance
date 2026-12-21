import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { notifications } from '@mantine/notifications'
import { api } from '../client'
import i18n from '../../i18n/index'
import { invalidatePeriodAggregates } from '../../lib/queryInvalidation'
import type { PotBalance, PotLedgerEntry, KidBalance, KidLedgerEntry } from '../types'

function showSaved() {
  notifications.show({ color: 'green', message: i18n.t('common.saved') })
}

// categories.parent_id drives the category_rollup view behind the period
// overview, and default_amount_cents is returned as each budget line's
// targetCents — invalidating only ['categories'] leaves every derived read
// stale for the query staleTime.
function invalidateDerivedTotals(qc: ReturnType<typeof useQueryClient>) {
  qc.invalidateQueries({ queryKey: ['period'] })
  invalidatePeriodAggregates(qc)
}

export interface Category {
  id: number
  name: string
  defaultAmountCents: number
  isItemized: boolean
  includeInTemplate: boolean
  sortOrder: number
  archivedAt?: string
  parentId?: number
  autofillActual?: boolean
  savingsPotId?: number | null
  isSavingsDeposit?: boolean
  isExternalSavings?: boolean
}

export interface CategoryAlias {
  id: number
  aliasName: string
  parentCategoryId: number
}

export interface IncomeSource {
  id: number
  name: string
  defaultAmountCents: number
  isItemized: boolean
  includeInTemplate: boolean
  sortOrder: number
  archivedAt?: string
  autofillActual?: boolean
}

export interface Pot {
  id: number
  name: string
  kind: string
  sortOrder: number
  targetCents?: number
  targetDate?: string
  archivedAt?: string
}

export function useCategories() {
  return useQuery<Category[]>({
    queryKey: ['categories'],
    queryFn: () => api.get<Category[]>('/api/categories'),
  })
}

export function useCreateCategory() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: { name: string; defaultAmountCents: number; isItemized: boolean; includeInTemplate: boolean; sortOrder: number; parentId?: number | null; autofillActual?: boolean; savingsPotId?: number | null }) =>
      api.post('/api/categories', body),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ['categories'] }); showSaved() },
  })
}

export function useUpdateCategory() {
  const qc = useQueryClient()
  return useMutation({
    // PUT replaces the whole row, so savingsPotId must always be sent.
    mutationFn: ({ id, ...body }: { id: number; name: string; defaultAmountCents: number; isItemized: boolean; includeInTemplate: boolean; parentId?: number | null; autofillActual?: boolean; savingsPotId: number | null }) =>
      api.put(`/api/categories/${id}`, body),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ['categories'] }); invalidateDerivedTotals(qc); showSaved() },
  })
}

// Settings › Savings: which category the month page's deposits book into, and
// which one holds external savings. null means none.
export function useUpdateSavingsSettings() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: { savingsCategoryId: number | null; externalSavingsCategoryId: number | null }) =>
      api.put('/api/savings-settings', body),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ['categories'] }); invalidateDerivedTotals(qc); showSaved() },
  })
}

export function useCategoryAliases() {
  return useQuery<CategoryAlias[]>({
    queryKey: ['category-aliases'],
    queryFn: () => api.get<CategoryAlias[]>('/api/category-aliases'),
  })
}

export function useCreateCategoryAlias() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: { aliasName: string; parentCategoryId: number }) =>
      api.post('/api/category-aliases', body),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ['category-aliases'] }); showSaved() },
  })
}

export function useDeleteCategoryAlias() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.delete(`/api/category-aliases/${id}`),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ['category-aliases'] }); showSaved() },
  })
}

export function useArchiveCategory() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.post(`/api/categories/${id}/archive`),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ['categories'] }); invalidateDerivedTotals(qc); showSaved() },
  })
}

export function useIncomeSources() {
  return useQuery<IncomeSource[]>({
    queryKey: ['income-sources'],
    queryFn: () => api.get<IncomeSource[]>('/api/income-sources'),
  })
}

export function useCreateIncomeSource() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: { name: string; defaultAmountCents: number; isItemized: boolean; includeInTemplate: boolean; sortOrder: number; autofillActual?: boolean }) =>
      api.post('/api/income-sources', body),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ['income-sources'] }); showSaved() },
  })
}

export function useUpdateIncomeSource() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...body }: { id: number; name: string; defaultAmountCents: number; isItemized: boolean; includeInTemplate: boolean; sortOrder: number; autofillActual?: boolean }) =>
      api.put(`/api/income-sources/${id}`, body),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ['income-sources'] }); invalidateDerivedTotals(qc); showSaved() },
  })
}

export function useArchiveIncomeSource() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.post(`/api/income-sources/${id}/archive`),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ['income-sources'] }); invalidateDerivedTotals(qc); showSaved() },
  })
}

export function usePots() {
  return useQuery<Pot[]>({
    queryKey: ['pots'],
    queryFn: () => api.get<Pot[]>('/api/pots'),
  })
}

export function useCreatePot() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: { name: string; kind: string; sortOrder: number; targetCents?: number | null; targetDate?: string | null }) =>
      api.post('/api/pots', body),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ['pots'] }); showSaved() },
  })
}

export function useUpdatePot() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...body }: { id: number; name: string; kind: string; sortOrder: number; targetCents?: number | null; targetDate?: string | null }) =>
      api.put(`/api/pots/${id}`, body),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['pots'] })
      qc.invalidateQueries({ queryKey: ['pot-balances'] })
      showSaved()
    },
  })
}

export function useArchivePot() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.post(`/api/pots/${id}/archive`),
    onSuccess: () => { qc.invalidateQueries({ queryKey: ['pots'] }); showSaved() },
  })
}

export function usePotBalances() {
  return useQuery<PotBalance[]>({
    queryKey: ['pot-balances'],
    queryFn: () => api.get<PotBalance[]>('/api/pots/balances'),
  })
}

export function usePotLedger(potId: number | undefined) {
  return useQuery<PotLedgerEntry[]>({
    queryKey: ['pot-ledger', potId],
    queryFn: () => api.get<PotLedgerEntry[]>(`/api/pots/${potId}/ledger`),
    enabled: potId != null,
  })
}

// A booked withdrawal changes its month's surplus, so these also refresh the
// period overview and the aggregates, not just the pot's own ledger. Ledger
// keys are prefix-invalidated because update/delete don't know the pot id
// (a withdrawal row is deleted from MonthOverview, not from its pot page).
function invalidatePotEntryDependents(qc: ReturnType<typeof useQueryClient>) {
  qc.invalidateQueries({ queryKey: ['pot-ledger'] })
  qc.invalidateQueries({ queryKey: ['pot-balances'] })
  qc.invalidateQueries({ queryKey: ['trends-pot-balances'] })
  qc.invalidateQueries({ queryKey: ['year-summary'] })
  qc.invalidateQueries({ queryKey: ['period'] })
  qc.invalidateQueries({ queryKey: ['periods'] })
  invalidatePeriodAggregates(qc)
}

export function useCreatePotEntry(potId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: { entryType: string; amountCents: number; description: string; entryDate?: string; periodId?: number }) =>
      api.post(`/api/pots/${potId}/entries`, body),
    onSuccess: () => invalidatePotEntryDependents(qc),
  })
}

export function useUpdatePotEntry() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, amountCents }: { id: number; amountCents: number }) =>
      api.patch(`/api/pot-entries/${id}`, { amountCents }),
    onSuccess: () => invalidatePotEntryDependents(qc),
  })
}

export function useDeletePotEntry() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.delete(`/api/pot-entries/${id}`),
    onSuccess: () => invalidatePotEntryDependents(qc),
  })
}

export interface Kid {
  id: number
  name: string
  sortOrder: number
  archivedAt?: string
  reportedBalanceCents?: number
  reportedBalanceDate?: string
}

export function useKids() {
  return useQuery<Kid[]>({
    queryKey: ['kids'],
    queryFn: () => api.get<Kid[]>('/api/kids'),
  })
}

// Every kid, archived ones too: only the settings tab manages those. Shares
// the ['kids'] prefix so the same invalidation refreshes both lists.
export function useAllKids() {
  return useQuery<Kid[]>({
    queryKey: ['kids', 'all'],
    queryFn: () => api.get<Kid[]>('/api/kids?includeArchived=true'),
  })
}

function invalidateKids(qc: ReturnType<typeof useQueryClient>) {
  qc.invalidateQueries({ queryKey: ['kids'] })
  qc.invalidateQueries({ queryKey: ['kid-balances'] })
}

export function useCreateKid() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: { name: string; sortOrder: number }) => api.post('/api/kids', body),
    onSuccess: () => { invalidateKids(qc); showSaved() },
  })
}

export function useUpdateKid() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...body }: { id: number; name: string; sortOrder: number }) => api.put(`/api/kids/${id}`, body),
    onSuccess: () => { invalidateKids(qc); showSaved() },
  })
}

export function useArchiveKid() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.post(`/api/kids/${id}/archive`),
    onSuccess: () => { invalidateKids(qc); showSaved() },
  })
}

export function useKidBalances() {
  return useQuery<KidBalance[]>({
    queryKey: ['kid-balances'],
    queryFn: () => api.get<KidBalance[]>('/api/kids/balances'),
  })
}

export function useUpdateKidReportedBalance() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...body }: { id: number; reportedBalanceCents: number | null; reportedBalanceDate: string | null }) =>
      api.patch(`/api/kids/${id}/reported-balance`, body),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['kid-balances'] })
      showSaved()
    },
  })
}

export function useKidLedger(kidId: number | undefined) {
  return useQuery<KidLedgerEntry[]>({
    queryKey: ['kid-ledger', kidId],
    queryFn: () => api.get<KidLedgerEntry[]>(`/api/kids/${kidId}/ledger`),
    enabled: kidId != null,
  })
}

// A kid withdrawal can be booked into a month, so it changes that month's
// surplus and every aggregate, just like a pot entry does.
function invalidateKidEntryDependents(qc: ReturnType<typeof useQueryClient>, kidId?: number) {
  qc.invalidateQueries({ queryKey: kidId == null ? ['kid-ledger'] : ['kid-ledger', kidId] })
  qc.invalidateQueries({ queryKey: ['kid-balances'] })
  invalidatePotEntryDependents(qc)
}

export function useCreateKidLedgerEntry(kidId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: { owner: 'ours' | 'theirs'; entryType: string; amountCents: number; description: string; entryDate?: string; periodId?: number }) =>
      api.post(`/api/kids/${kidId}/entries`, body),
    onSuccess: () => invalidateKidEntryDependents(qc, kidId),
  })
}

export function useUpdateKidLedgerEntry(kidId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, owner, amountCents }: { id: number; owner: 'ours' | 'theirs'; amountCents: number }) =>
      api.patch(`/api/kid-entries/${id}`, { owner, amountCents }),
    onSuccess: () => invalidateKidEntryDependents(qc, kidId),
  })
}

// kidId is optional: the month overview deletes a booked kid withdrawal without
// knowing which kid page is cached, so it refreshes every kid ledger.
export function useDeleteKidLedgerEntry(kidId?: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) => api.delete(`/api/kid-entries/${id}`),
    onSuccess: () => invalidateKidEntryDependents(qc, kidId),
  })
}
