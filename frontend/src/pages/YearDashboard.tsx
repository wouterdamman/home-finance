import { useState } from 'react'
import { useParams, Link, useNavigate } from 'react-router-dom'
import { Title, Table, Text, Button, Group, Skeleton, Alert, Badge, SimpleGrid, Paper, ActionIcon, ScrollArea, Stack, Progress, UnstyledButton } from '@mantine/core'
import { useMediaQuery } from '@mantine/hooks'
import { CompositeChart } from '@mantine/charts'
import { notifications } from '@mantine/notifications'
import { IconChevronLeft, IconChevronRight } from '@tabler/icons-react'
import { useTranslation } from 'react-i18next'
import { useYearSummary, useCreatePeriod, useLockYear, useUnlockYear, useYears } from '../api/hooks/usePeriods'
import { useMe } from '../api/hooks/useMe'
import MoneyText from '../components/MoneyText'
import ReauthConfirmModal from '../components/ReauthConfirmModal'
import { getErrorMessage } from '../api/client'
import { formatCents, formatCentsCompact } from '../lib/money'
import { niceAxisTicksSigned, categoryTickInterval } from '../lib/chartAxis'
import { useChartPalette } from '../contexts/ChartPaletteContext'
import MobileList, { MobileListRow } from '../components/mobile/MobileList'

const MONTHS_NL = ['Jan','Feb','Mar','Apr','Mei','Jun','Jul','Aug','Sep','Okt','Nov','Dec']
const MONTHS_EN = ['Jan','Feb','Mar','Apr','May','Jun','Jul','Aug','Sep','Oct','Nov','Dec']

export default function YearDashboard() {
  const { year } = useParams<{ year: string }>()
  const y = Number(year)
  const { t, i18n } = useTranslation()
  const navigate = useNavigate()
  const isMobile = useMediaQuery('(max-width: 47.99em)')
  const { palette } = useChartPalette()
  const { data, isLoading, error } = useYearSummary(y)
  const { data: years } = useYears()
  const { data: me } = useMe()
  const isAdmin = me?.role === 'admin'
  const createPeriod = useCreatePeriod()
  const lockYear = useLockYear(y)
  const unlockYear = useUnlockYear(y)
  const months = i18n.language.startsWith('nl') ? MONTHS_NL : MONTHS_EN

  const [lockModalOpen, setLockModalOpen] = useState(false)
  const [unlockModalOpen, setUnlockModalOpen] = useState(false)

  if (isLoading) return <Skeleton h={400} />
  if (error) return <Alert color="red">{t('common.error')}</Alert>
  if (!data) return null

  const isLocked = data.locked
  const locale = i18n.language.startsWith('nl') ? 'nl-NL' : 'en-US'
  const savingsPotBalances = data.potBalances.filter((p) => p.kind !== 'carryover')
  const hasPrevYear = (years ?? []).includes(y - 1)
  const hasNextYear = (years ?? []).includes(y + 1)

  const chartData = data.months.map((m) => ({
    month: months[m.month - 1],
    [t('year.income')]: m.incomeTotalCents / 100,
    [t('year.expenses')]: m.expenseTotalCents / 100,
    [t('year.surplus')]: m.surplusCents / 100,
  }))
  const chartValues = data.months.flatMap((m) => [m.incomeTotalCents, m.expenseTotalCents, m.surplusCents])
  const chartMaxValue = Math.max(...chartValues, 0) / 100
  const chartMinValue = Math.min(...chartValues, 0) / 100
  const chartTicks = niceAxisTicksSigned(chartMinValue, chartMaxValue)
  const chartXAxisProps = { interval: categoryTickInterval(chartData.length) }
  const chartYAxisProps = { tickFormatter: (v: number) => formatCentsCompact(Math.round(v * 100), locale), width: 56, ticks: chartTicks, domain: [chartTicks[0], chartTicks[chartTicks.length - 1]] }

  const handleLock = () => {
    lockYear.mutate(undefined, {
      onSuccess: () => setLockModalOpen(false),
      onError: (e: unknown) => notifications.show({ color: 'red', message: getErrorMessage(e, t('common.error')) }),
    })
  }

  const handleUnlock = () => {
    unlockYear.mutate(undefined, {
      onSuccess: () => setUnlockModalOpen(false),
      onError: (e: unknown) => notifications.show({ color: 'red', message: getErrorMessage(e, t('common.error')) }),
    })
  }

  const monthsWithData = data.months.filter((m) => m.periodId).length
  const closedCount = data.months.filter((m) => m.status === 'closed').length
  const avgDivisor = Math.max(monthsWithData, 1)
  const surplusPct = data.yearIncomeTotalCents > 0 ? Math.round((data.yearSurplusCents / data.yearIncomeTotalCents) * 100) : 0
  const savedTotal = savingsPotBalances.reduce((sum, p) => sum + p.balanceCents, 0)
  const nextOpen = data.months.find((m) => m.periodId && m.status !== 'closed')
  const cardStyle = { background: 'var(--hf-surface)', borderColor: 'var(--hf-border)', borderRadius: 14 }
  const navBtnStyle = { background: 'var(--hf-surface)', borderColor: 'var(--hf-border)', color: 'var(--hf-text2)' }

  if (isMobile) {
    return (
      <Stack gap="md">
        <Group justify="space-between" wrap="nowrap">
          <ActionIcon variant="subtle" disabled={!hasPrevYear} aria-label={t('year.prevYear')} onClick={() => navigate(`/years/${y - 1}`)}>
            <IconChevronLeft size={18} />
          </ActionIcon>
          <Group gap="xs">
            <Title order={3}>{y}</Title>
            {isLocked && <Badge color="red">{t('year.locked')}</Badge>}
          </Group>
          <ActionIcon variant="subtle" disabled={!hasNextYear} aria-label={t('year.nextYear')} onClick={() => navigate(`/years/${y + 1}`)}>
            <IconChevronRight size={18} />
          </ActionIcon>
        </Group>

        <SimpleGrid cols={2} spacing="sm" component="section" aria-label={t('yearDash.totals')}>
          {[
            { label: t('year.income'), cents: data.yearIncomeTotalCents, color: undefined },
            { label: t('year.expenses'), cents: data.yearExpenseTotalCents, color: 'var(--hf-red)' },
            { label: t('year.surplus'), cents: data.yearSurplusCents, color: data.yearSurplusCents < 0 ? 'var(--hf-red)' : 'var(--hf-accent)' },
            { label: t('yearDash.saved'), cents: savedTotal, color: undefined },
          ].map((k) => (
            <Paper key={k.label} withBorder p="sm" style={cardStyle}>
              <Text fz={12} c="var(--hf-text2)">{k.label}</Text>
              <MoneyText cents={k.cents} fz={20} fw={700} c={k.color} />
            </Paper>
          ))}
        </SimpleGrid>

        {chartData.some((d) => d[t('year.income')] || d[t('year.expenses')]) && (
          <Paper p="sm" withBorder style={cardStyle}>
            <CompositeChart
              h={160}
              gridColor="var(--hf-border)"
              data={chartData}
              dataKey="month"
              withLegend={false}
              valueFormatter={(v) => formatCents(Math.round(v * 100), locale)}
              xAxisProps={chartXAxisProps}
              yAxisProps={chartYAxisProps}
              series={[
                { name: t('year.income'), color: palette.income, type: 'bar' },
                { name: t('year.expenses'), color: palette.expenses, type: 'bar' },
                { name: t('year.surplus'), color: palette.surplus, type: 'line' },
              ]}
            />
          </Paper>
        )}

        {savingsPotBalances.length > 0 && (
          <ScrollArea type="auto" offsetScrollbars>
            <Group wrap="nowrap" gap="sm">
              {savingsPotBalances.map((p) => (
                <Paper key={p.potId} component={Link} to={`/pots/${p.potId}`} p="sm" withBorder miw={140} style={{ ...cardStyle, textDecoration: 'none', color: 'inherit' }}>
                  <Text size="xs" c="dimmed" truncate>{p.name}</Text>
                  <MoneyText cents={p.balanceCents} fw={700} />
                </Paper>
              ))}
            </Group>
          </ScrollArea>
        )}

        <MobileList>
          {data.months.map((m) => (
            <MobileListRow
              key={m.month}
              title={months[m.month - 1]}
              subtitle={m.status
                ? [t(`common.${m.status}`), m.withdrawalsCents ? `${t('year.withdrawals')}: ${formatCents(m.withdrawalsCents, locale)}` : null].filter(Boolean).join(' · ')
                : t('year.createMonth')}
              trailing={m.periodId ? <MoneyText cents={m.surplusCents} colored fw={600} /> : undefined}
              to={m.periodId ? `/months/${y}/${m.month}` : undefined}
              onClick={!m.periodId && !isLocked ? () => createPeriod.mutate({ year: y, month: m.month }) : undefined}
              chevron
            />
          ))}
        </MobileList>

        {isAdmin && (
          <Group justify="center">
            {isLocked ? (
              <Button size="xs" color="orange" variant="subtle" onClick={() => setUnlockModalOpen(true)}>
                {t('year.unlockAction')}
              </Button>
            ) : (
              <Button size="xs" color="red" variant="subtle" onClick={() => setLockModalOpen(true)}>
                {t('year.lockAction')}
              </Button>
            )}
          </Group>
        )}

        <ReauthConfirmModal
          opened={lockModalOpen}
          onClose={() => setLockModalOpen(false)}
          title={t('year.lockTitle')}
          warningText={t('year.lockWarning', { year: y })}
          confirmLabel={t('year.lockConfirm')}
          confirmColor="red"
          loading={lockYear.isPending}
          onConfirm={handleLock}
        />

        <ReauthConfirmModal
          opened={unlockModalOpen}
          onClose={() => setUnlockModalOpen(false)}
          title={t('year.unlockTitle')}
          warningText={t('year.unlockWarning', { year: y })}
          confirmLabel={t('year.unlockConfirm')}
          confirmColor="orange"
          loading={unlockYear.isPending}
          onConfirm={handleUnlock}
        />
      </Stack>
    )
  }

  const kpi = (label: string, cents: number, sub: string, color?: string) => (
    <Paper withBorder p="md" px="lg" style={cardStyle}>
      <Text fz={13} c="var(--hf-text2)">{label}</Text>
      <MoneyText cents={cents} fz={26} fw={700} style={{ letterSpacing: '-0.01em' }} c={color} />
      <Text fz={12} c="var(--hf-muted)">{sub}</Text>
    </Paper>
  )

  return (
    <Stack gap="lg" maw={1240}>
      <Group gap="md" wrap="wrap">
        <ActionIcon variant="default" size={40} radius="md" style={navBtnStyle} disabled={!hasPrevYear} aria-label={t('year.prevYear')} onClick={() => navigate(`/years/${y - 1}`)}>
          <IconChevronLeft size={18} />
        </ActionIcon>
        <Title order={1} fz={28} style={{ letterSpacing: '-0.02em' }}>{t('year.title', { year: y })}</Title>
        <ActionIcon variant="default" size={40} radius="md" style={navBtnStyle} disabled={!hasNextYear} aria-label={t('year.nextYear')} onClick={() => navigate(`/years/${y + 1}`)}>
          <IconChevronRight size={18} />
        </ActionIcon>
        <Badge variant="outline" size="lg" color="gray" tt="none" fw={400} style={{ color: 'var(--hf-text2)', borderColor: 'var(--hf-border)' }}>
          {t('yearDash.closedCount', { closed: closedCount, total: 12 })}
        </Badge>
        {isLocked && <Badge color="red">{t('year.locked')}</Badge>}
        <Group gap="xs" ml="auto">
          {isAdmin && (
            isLocked ? (
              <Button size="xs" color="orange" variant="subtle" onClick={() => setUnlockModalOpen(true)}>
                {t('year.unlockAction')}
              </Button>
            ) : (
              <Button size="xs" color="red" variant="subtle" onClick={() => setLockModalOpen(true)}>
                {t('year.lockAction')}
              </Button>
            )
          )}
          {nextOpen && (
            <Button component={Link} to={`/months/${y}/${nextOpen.month}`} size="md">
              {t('yearDash.goToMonth', { month: months[nextOpen.month - 1] })}
            </Button>
          )}
        </Group>
      </Group>

      <SimpleGrid cols={{ base: 2, md: 4 }} spacing="md" component="section" aria-label={t('yearDash.totals')}>
        {kpi(t('year.income'), data.yearIncomeTotalCents, t('yearDash.avgPerMonth', { amount: formatCents(Math.round(data.yearIncomeTotalCents / avgDivisor), locale) }))}
        {kpi(t('year.expenses'), data.yearExpenseTotalCents, t('yearDash.avgPerMonth', { amount: formatCents(Math.round(data.yearExpenseTotalCents / avgDivisor), locale) }), 'var(--hf-red)')}
        {kpi(t('year.surplus'), data.yearSurplusCents, t('yearDash.pctOfIncome', { percent: surplusPct }), data.yearSurplusCents < 0 ? 'var(--hf-red)' : 'var(--hf-accent)')}
        {kpi(t('yearDash.totalSaved'), savedTotal, t('yearDash.inPots', { count: savingsPotBalances.length }))}
      </SimpleGrid>

      {chartData.some((d) => d[t('year.income')] || d[t('year.expenses')]) && (
        <Paper withBorder p="lg" style={cardStyle}>
          <Title order={2} fz={16} fw={600} mb="md">{t('yearDash.perMonth')}</Title>
          <CompositeChart
            h={260}
            data={chartData}
            dataKey="month"
            withLegend
            legendProps={{ verticalAlign: 'top', height: 36 }}
            gridColor="var(--hf-border)"
            valueFormatter={(v) => formatCents(Math.round(v * 100), locale)}
            xAxisProps={chartXAxisProps}
            yAxisProps={chartYAxisProps}
            series={[
              { name: t('year.income'), color: palette.income, type: 'bar' },
              { name: t('year.expenses'), color: palette.expenses, type: 'bar' },
              { name: t('year.surplus'), color: palette.surplus, type: 'line' },
            ]}
          />
        </Paper>
      )}

      <Group gap="lg" align="flex-start" wrap="wrap">
        <Paper withBorder style={{ ...cardStyle, flex: '3 1 640px', minWidth: 0, overflow: 'hidden' }}>
          <Table.ScrollContainer minWidth={500}>
            <Table highlightOnHover verticalSpacing="xs" horizontalSpacing="md">
              <Table.Thead>
                <Table.Tr>
                  <Table.Th>{t('yearDash.month')}</Table.Th>
                  <Table.Th ta="right">{t('year.income')}</Table.Th>
                  <Table.Th ta="right">{t('year.expenses')}</Table.Th>
                  <Table.Th ta="right">{t('year.withdrawals')}</Table.Th>
                  <Table.Th ta="right">{t('year.surplus')}</Table.Th>
                  <Table.Th ta="right">{t('common.status')}</Table.Th>
                </Table.Tr>
              </Table.Thead>
              <Table.Tbody>
                {data.months.map((m) => (
                  <Table.Tr key={m.month}>
                    <Table.Td>
                      {m.periodId ? (
                        <Text component={Link} to={`/months/${y}/${m.month}`} fw={m.status === 'closed' ? 500 : 600} c={m.status === 'closed' ? 'var(--hf-text)' : 'var(--hf-accent)'} style={{ textDecoration: 'none' }}>
                          {months[m.month - 1]}{m.status !== 'closed' && <span aria-hidden="true"> →</span>}
                        </Text>
                      ) : (
                        <Group gap="xs">
                          <Text c="dimmed">{months[m.month - 1]}</Text>
                          {!isLocked && (
                            <Button
                              size="compact-xs"
                              variant="subtle"
                              loading={createPeriod.isPending}
                              onClick={() => createPeriod.mutate({ year: y, month: m.month })}
                            >
                              + {t('year.createMonth')}
                            </Button>
                          )}
                        </Group>
                      )}
                    </Table.Td>
                    <Table.Td ta="right"><MoneyText cents={m.incomeTotalCents} /></Table.Td>
                    <Table.Td ta="right"><MoneyText cents={m.expenseTotalCents} /></Table.Td>
                    <Table.Td ta="right"><MoneyText cents={m.withdrawalsCents} /></Table.Td>
                    <Table.Td ta="right"><MoneyText cents={m.surplusCents} colored /></Table.Td>
                    <Table.Td ta="right">
                      {m.status ? (
                        <Text fz={13} c={m.status === 'closed' ? 'var(--hf-muted)' : 'var(--hf-accent)'}>{t(`common.${m.status}`)}</Text>
                      ) : '-'}
                    </Table.Td>
                  </Table.Tr>
                ))}
              </Table.Tbody>
              <Table.Tfoot>
                <Table.Tr fw={700}>
                  <Table.Th>{t('year.yearTotal')}</Table.Th>
                  <Table.Th ta="right"><MoneyText cents={data.yearIncomeTotalCents} fw={700} /></Table.Th>
                  <Table.Th ta="right"><MoneyText cents={data.yearExpenseTotalCents} fw={700} /></Table.Th>
                  <Table.Th ta="right"><MoneyText cents={data.yearWithdrawalsTotalCents} fw={700} /></Table.Th>
                  <Table.Th ta="right"><MoneyText cents={data.yearSurplusCents} colored fw={700} /></Table.Th>
                  <Table.Th />
                </Table.Tr>
              </Table.Tfoot>
            </Table>
          </Table.ScrollContainer>
        </Paper>

        {savingsPotBalances.length > 0 && (
          <Paper withBorder p="lg" component="section" aria-label={t('pots.title')} style={{ ...cardStyle, flex: '2 1 300px', minWidth: 0 }}>
            <Group justify="space-between" align="baseline" mb="md">
              <Stack gap={0}>
                <Title order={2} fz={16} fw={600}>{t('pots.title')}</Title>
                {y < new Date().getFullYear() && <Text fz={12} c="var(--hf-muted)">{t('yearDash.potsAsOf', { year: y })}</Text>}
              </Stack>
              <Text component={Link} to="/pots" fz={13} fw={500} c="var(--hf-accent)" style={{ textDecoration: 'none' }}>{t('yearDash.viewAll')}</Text>
            </Group>
            <Stack gap="md">
              {savingsPotBalances.map((p) => {
                const hasTarget = p.targetCents != null && p.targetCents > 0
                const pct = hasTarget ? Math.min(100, Math.max(0, Math.round((p.balanceCents / p.targetCents!) * 100))) : null
                return (
                  <UnstyledButton key={p.potId} component={Link} to={`/pots/${p.potId}`} style={{ display: 'flex', flexDirection: 'column', gap: 6, textDecoration: 'none', color: 'inherit' }}>
                    <Group justify="space-between" wrap="nowrap" fz={14}>
                      <Text fz={14} fw={500}>{p.name}</Text>
                      <Text fz={14} c="var(--hf-text2)">
                        {formatCents(p.balanceCents, locale)}
                        {hasTarget && <Text span c="var(--hf-muted)"> / {formatCents(p.targetCents!, locale)}</Text>}
                      </Text>
                    </Group>
                    {pct != null && <Progress value={pct} size={8} radius="xl" color="var(--hf-chart-income)" bg="var(--hf-elevated)" aria-label={`${p.name}: ${pct}%`} />}
                  </UnstyledButton>
                )
              })}
            </Stack>
          </Paper>
        )}
      </Group>

      <ReauthConfirmModal
        opened={lockModalOpen}
        onClose={() => setLockModalOpen(false)}
        title={t('year.lockTitle')}
        warningText={t('year.lockWarning', { year: y })}
        confirmLabel={t('year.lockConfirm')}
        confirmColor="red"
        loading={lockYear.isPending}
        onConfirm={handleLock}
      />

      <ReauthConfirmModal
        opened={unlockModalOpen}
        onClose={() => setUnlockModalOpen(false)}
        title={t('year.unlockTitle')}
        warningText={t('year.unlockWarning', { year: y })}
        confirmLabel={t('year.unlockConfirm')}
        confirmColor="orange"
        loading={unlockYear.isPending}
        onConfirm={handleUnlock}
      />
    </Stack>
  )
}
