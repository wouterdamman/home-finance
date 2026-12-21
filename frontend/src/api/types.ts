export type UserRole = 'admin' | 'user'

export interface User {
  id: number
  email: string
  displayName: string
  role: UserRole
  avatarUrl?: string | null
  // Set when an admin took this user's access away.
  deactivatedAt?: string | null
}

// Category, Pot and IncomeSource deliberately live in api/hooks/useSettings.ts
// only — the copies that used to shadow them here were missing backend fields
// (includeInTemplate, archivedAt, parentId, autofillActual, targetCents...),
// so importing the wrong one silently dropped data.
export interface Period {
  id: number
  year: number
  month: number
  status: 'open' | 'closed'
  closedAt?: string
  incomeTotalCents?: number
  expenseTotalCents?: number
  withdrawalsCents?: number
  surplusCents?: number
}

export interface SavingsWithdrawal {
  id: number
  kind: 'pot' | 'kid'
  potId: number | null
  potName: string | null
  kidId: number | null
  kidName: string | null
  owner: 'ours' | 'theirs' | null
  amountCents: number
  description: string
  entryDate: string
}

// A deposit in the month page's savings section: a transaction in the savings
// category with a pot or kid destination. id is the transaction id.
// kind 'external' is a deposit outside the pots; description is the institution.
// kind 'other' is a savings transaction without a destination, booked before
// the savings section existed.
export interface SavingsDeposit extends Omit<SavingsWithdrawal, 'kind'> {
  kind: 'pot' | 'kid' | 'external' | 'other'
  status: 'expected' | 'paid'
  repeats: boolean
}

export interface IncomeEntry {
  id: number
  periodId?: number
  sourceId?: number
  label?: string
  amountCents: number
  entryType: 'normal' | 'carryover'
  notes: string
  sortOrder: number
  isItemized: boolean
  transactionsTotalCents: number
  effectiveCents: number
  // Expected (not yet received) rows of an itemized source: not in effectiveCents.
  expectedCents?: number
}

export interface BudgetLine {
  id: number
  periodId?: number
  categoryId?: number
  label?: string
  amountCents: number
  tracksTransactions: boolean
  transactionsTotalCents: number
  effectiveCents: number
  // Expected (not yet paid) transactions of a tracked line, or a fixed line's
  // amount while it is expected: not in effectiveCents.
  expectedCents?: number
  // A fixed line's own status; a tracked line is always 'paid'.
  status?: 'expected' | 'paid'
  targetCents: number
  sortOrder: number
}

// Where a transaction's money goes. Request side carries ids only; the
// response side (Transaction.destination) adds the display name.
export type Destination = { potId: number } | { kidId: number; owner: 'ours' | 'theirs' }

export type TransactionDestination =
  | { potId: number; potName: string }
  | { kidId: number; kidName: string; owner: 'ours' | 'theirs' }

export interface Transaction {
  id: number
  periodId: number
  categoryId: number
  amountCents: number
  description: string
  txDate?: string
  status: 'expected' | 'paid'
  destination: TransactionDestination | null
  linkedEntryId: number | null
}

export interface IncomeTransaction {
  id: number
  periodId: number
  sourceId: number
  amountCents: number
  description: string
  txDate?: string
  status: 'expected' | 'received'
}

export interface PotSplit {
  potId: number
  potName: string
  potKind: 'normal' | 'carryover'
  percentage: string
  projectedCents?: number
}

export interface PotBalance {
  potId: number
  name: string
  kind: 'normal' | 'carryover'
  balanceCents: number
  targetCents?: number
  targetDate?: string
}

export interface PotLedgerEntry {
  id: number
  potId: number
  periodId?: number
  entryType: string
  amountCents: number
  description: string
  entryDate: string
  runningBalance: number
  bookedPeriod?: { id: number; year: number; month: number; status: 'open' | 'closed' } | null
  transactionId: number | null
  link: { year: number; month: number; categoryId: number } | null
}

export interface MonthOverview {
  period: Period
  incomes: IncomeEntry[]
  incomeTotalCents: number
  // Expected rows are shown but not counted: these sum them apart.
  incomeExpectedCents?: number
  budgetLines: BudgetLine[]
  expenseTotalCents: number
  expenseExpectedCents?: number
  withdrawalsTotalCents: number
  savingsWithdrawals: SavingsWithdrawal[]
  depositsTotalCents: number
  depositsExpectedCents?: number
  savingsDeposits: SavingsDeposit[]
  surplusCents: number
  splits: PotSplit[]
  splitPercentageTotal: string
}

export interface KidBalance {
  kidId: number
  name: string
  oursCents: number
  theirsCents: number
  totalCents: number
  reportedBalanceCents?: number
  reportedBalanceDate?: string
}

export interface KidLedgerEntry {
  id: number
  kidId: number
  owner: 'ours' | 'theirs'
  entryType: string
  amountCents: number
  description: string
  entryDate: string
  runningOursCents: number
  runningTheirsCents: number
  transactionId: number | null
  link: { year: number; month: number; categoryId: number } | null
  bookedPeriod: { id: number; year: number; month: number; status: 'open' | 'closed' } | null
}

export interface YearSummaryMonth {
  month: number
  periodId?: number
  status?: 'open' | 'closed'
  incomeTotalCents: number
  expenseTotalCents: number
  withdrawalsCents: number
  surplusCents: number
}

export interface YearSummary {
  year: number
  locked: boolean
  months: YearSummaryMonth[]
  yearIncomeTotalCents: number
  yearExpenseTotalCents: number
  yearWithdrawalsTotalCents: number
  yearSurplusCents: number
  potBalances: PotBalance[]
}

export interface CategoryTotalsCategory {
  id: number
  name: string
}

export interface CategoryTotalsEntry {
  year: number
  month: number
  values: Record<string, number>
}

export interface CategoryTotals {
  categories: CategoryTotalsCategory[]
  entries: CategoryTotalsEntry[]
}

export interface YearTrend {
  year: number
  incomeTotalCents: number
  expenseTotalCents: number
  surplusCents: number
}

export interface TrendsMonthlyTotal {
  year: number
  month: number
  incomeTotalCents: number
  expenseTotalCents: number
  withdrawalsCents: number
  surplusCents: number
}

export interface TrendsIncomeSourcesSource {
  id: number
  name: string
}

export interface TrendsIncomeSourcesEntry {
  year: number
  month: number
  // Keyed by source id as a string; id "0" is the carryover bucket.
  values: Record<string, number>
}

export interface TrendsIncomeSources {
  sources: TrendsIncomeSourcesSource[]
  entries: TrendsIncomeSourcesEntry[]
}

export interface TrendsPotBalancesPot {
  id: number
  name: string
  kind: string
  targetCents?: number
  targetDate?: string
  // Set for pots that are archived but still have ledger history: their
  // past balances are worth charting, but they are not live savings goals
  // and must not be offered as if they were still being funded.
  archivedAt?: string
}

export interface TrendsPotBalancesEntry {
  year: number
  month: number
  // All keyed by pot id as a string.
  balances: Record<string, number>
  // Includes interest.
  inflow: Record<string, number>
  outflow: Record<string, number>
  // Interest only; already part of inflow.
  interest: Record<string, number>
}

export interface TrendsPotBalances {
  pots: TrendsPotBalancesPot[]
  entries: TrendsPotBalancesEntry[]
}

export interface TrendsDescription {
  description: string
  totalCents: number
  count: number
  firstYear: number
  firstMonth: number
  lastYear: number
  lastMonth: number
}

export interface ApiError {
  error: { code: string; message: string }
}

export interface ImportReportMonth {
  month: number
  incomeTotalCents: number
  expenseTotalCents: number
  surplusCents: number
  closed: boolean
}

export interface ImportReport {
  months: ImportReportMonth[]
  skippedSheets?: string[]
  /** Cells the importer could not read, or amounts it refused as out of range. */
  problems?: string[]
  /** Rows deleted per table, present only when the import reset master data. */
  resetCounts?: Record<string, number>
}

export interface AuditLogEntry {
  id: number
  createdAt: string
  userEmail?: string
  action: string
  entityType?: string
  entityId?: number
  details?: string
}

export interface IntegrationToken {
  id: number
  name: string
  tokenPrefix: string
  scopes: string[]
  createdAt: string
  lastUsedAt: string | null
  revokedAt: string | null
  expiresAt: string
  createdByEmail: string | null
}

export interface CreatedIntegrationToken extends IntegrationToken {
  token: string
}
