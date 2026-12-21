import { memo, useMemo, useState } from 'react'
import { Skeleton, Text, Select } from '@mantine/core'
import { useTranslation } from 'react-i18next'
import { useTrendsIncomeSources, useTrendsCategoryTotals, useTrendsMonthlyTotals } from '../../api/hooks/usePeriods'
import { incomeSourceLabel } from '../../lib/incomeSourceLabel'
import { categoryLabel, UNCATEGORIZED_CATEGORY_ID } from '../../lib/categoryLabel'
import { monthNames } from '../../lib/monthNames'
import { foldFlows, MAX_NODES_PER_SIDE, type FlowInput, type FoldedFlow } from '../../lib/sankeyLayout'
import MoneyFlowSankey from './MoneyFlowSankey'

interface Props {
  year: number
}

// Self-contained, own year like monthCompare/allTimeTrend/savingsRate —
// independent of the page's global year filter. The period (whole year or one
// month) is local state: it is a view choice, not part of the saved config.
function SankeyFlowWidget({ year }: Props) {
  const { t, i18n } = useTranslation()
  const locale = i18n.language.startsWith('nl') ? 'nl-NL' : 'en-US'
  const [month, setMonth] = useState('0')

  const incomeQuery = useTrendsIncomeSources()
  const catQuery = useTrendsCategoryTotals()
  const monthlyQuery = useTrendsMonthlyTotals()

  const incomeData = incomeQuery.data
  const catData = catQuery.data
  const monthlyTotals = monthlyQuery.data

  const flows = useMemo(() => {
    if (!incomeData || !catData || !monthlyTotals) return null
    const m = Number(month)
    const inPeriod = (e: { year: number; month: number }) => e.year === year && (m === 0 || e.month === m)

    const sources: FlowInput[] = incomeData.sources.map((s) => ({
      key: String(s.id),
      label: incomeSourceLabel(s, t),
      kind: 'income',
      cents: incomeData.entries.filter(inPeriod).reduce((sum, e) => sum + (e.values[String(s.id)] ?? 0), 0),
    }))

    // The synthetic id-0 "Uncategorised" bucket (label-only budget lines) is
    // excluded here and re-derived as the gap against the real expense total,
    // same as CategoryShareWidget; including both would count it twice.
    const categories: FlowInput[] = catData.categories
      .filter((c) => c.id !== UNCATEGORIZED_CATEGORY_ID)
      .map((c) => ({
        key: `c${c.id}`,
        label: categoryLabel(c, t),
        kind: 'expense',
        cents: catData.entries.filter(inPeriod).reduce((sum, e) => sum + (e.values[String(c.id)] ?? 0), 0),
      }))
    const categoriesSum = categories.reduce((sum, c) => sum + Math.max(0, c.cents), 0)
    const expenseTotal = monthlyTotals.filter(inPeriod).reduce((sum, e) => sum + e.expenseTotalCents, 0)
    const uncategorized = Math.max(0, expenseTotal - categoriesSum)

    // Pots are deliberately not drawn as destinations: a pot's inflow mixes
    // the surplus split with deposits that are already expense lines, so
    // adding it would count the same money twice. What is left after expenses
    // is the surplus, which is what ends up in the pots.
    // Booked withdrawals from pots count towards the surplus everywhere else
    // (surplus = income - expenses + withdrawals), so they are a source here.
    const withdrawals = monthlyTotals.filter(inPeriod).reduce((sum, e) => sum + (e.withdrawalsCents ?? 0), 0)
    if (withdrawals > 0) {
      sources.push({ key: 'withdrawals', label: t('trends.sankeyWithdrawals'), kind: 'income', cents: withdrawals })
    }
    const incomeTotal = sources.reduce((sum, s) => sum + Math.max(0, s.cents), 0)
    const spent = categoriesSum + uncategorized
    const surplus = Math.max(0, incomeTotal - spent)

    // Only expenses compete for the "Other" fold: the surplus node is
    // the headline ("what is left") and must never be folded away.
    const room = MAX_NODES_PER_SIDE - (surplus > 0 ? 1 : 0)
    const spendEntries: FlowInput[] = [
      ...categories,
      ...(uncategorized > 0 ? [{ key: 'uncat', label: t('trends.uncategorizedCategory'), kind: 'expense' as const, cents: uncategorized }] : []),
    ]
    const destinations: FoldedFlow[] = [
      ...foldFlows(spendEntries, t('trends.otherCategories'), 'expense', room),
      ...(surplus > 0 ? [{ key: 'surplus', label: t('trends.sankeySurplus'), kind: 'surplus' as const, cents: surplus, isOther: false }] : []),
    ]
    return {
      sources: foldFlows(sources, t('trends.otherSource'), 'income'),
      destinations,
    }
  }, [incomeData, catData, monthlyTotals, year, month, t])

  const names = monthNames(i18n.language)
  const periodData = [
    { value: '0', label: t('trends.sankeyWholeYear') },
    ...names.map((n, i) => ({ value: String(i + 1), label: n })),
  ]

  if (incomeQuery.isLoading || catQuery.isLoading || monthlyQuery.isLoading) {
    return <Skeleton h="100%" />
  }
  if (!flows) return <Text size="sm" c="dimmed">{t('trends.noData')}</Text>

  return (
    <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column', gap: 8 }}>
      <Select
        size="xs"
        w={160}
        aria-label={t('trends.sankeyPeriod')}
        data={periodData}
        value={month}
        onChange={(v) => v && setMonth(v)}
        allowDeselect={false}
        comboboxProps={{ withinPortal: true }}
      />
      {flows.sources.length === 0 && flows.destinations.length === 0 ? (
        <Text size="sm" c="dimmed">{t('trends.noData')}</Text>
      ) : (
        <MoneyFlowSankey
          sources={flows.sources}
          destinations={flows.destinations}
          hubLabel={t('trends.incomeHubLabel')}
          locale={locale}
        />
      )}
    </div>
  )
}

// Memoized so toggling edit mode / opening the config modal / changing the
// page's year Select doesn't re-render and re-lay-out every chart on the grid.
export default memo(SankeyFlowWidget)
