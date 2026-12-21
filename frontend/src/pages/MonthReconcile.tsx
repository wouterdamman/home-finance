import { useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import { Alert, Badge, Button, FileInput, Group, Skeleton, Stack, Table, Text, Title } from '@mantine/core'
import { useMediaQuery } from '@mantine/hooks'
import { IconFileSpreadsheet } from '@tabler/icons-react'
import { useTranslation } from 'react-i18next'
import { useYearSummary } from '../api/hooks/usePeriods'
import { useReconcile, type ReconcileAppItem, type ReconcileBankRow, type ReconcileResult } from '../api/hooks/useReconcile'
import MoneyText from '../components/MoneyText'
import EmptyState from '../components/EmptyState'
import MobileList, { MobileListRow } from '../components/mobile/MobileList'

// Compares a bank export with the month. The file goes to the server for the
// comparison only and is not kept; nothing in the month changes here.
export default function MonthReconcile() {
  const { year, month } = useParams<{ year: string; month: string }>()
  const { t } = useTranslation()
  const y = Number(year)
  const m = Number(month)
  const summary = useYearSummary(y)
  const monthData = summary.data?.months?.find((mo) => mo.month === m)
  const periodId = monthData?.periodId
  // A closed month takes no new transactions, so there is nothing to add to.
  const canAdd = monthData?.status !== 'closed'
  const reconcile = useReconcile(periodId)
  const [file, setFile] = useState<File | null>(null)
  const result = reconcile.data

  if (summary.isLoading) return <Skeleton h={300} />
  if (summary.error) return <Alert color="red">{t('common.error')}</Alert>
  if (!periodId) return (
    <Alert color="yellow">
      {t('month.notFound')} <Text component={Link} to={`/years/${y}`} c="blue">{t('common.back')}</Text>
    </Alert>
  )

  return (
    <Stack gap="md">
      <Group>
        <Text component={Link} to={`/months/${y}/${m}`} c="blue" size="sm">← {t('month.overviewLink')}</Text>
        <Title order={2}>{t('reconcile.title', { month: m, year: y })}</Title>
      </Group>
      <Text size="sm" c="dimmed">{t('reconcile.description')}</Text>
      <Group align="flex-end" wrap="wrap">
        <FileInput
          style={{ flex: '1 1 240px' }}
          label={t('reconcile.file')}
          placeholder={t('reconcile.filePlaceholder')}
          accept=".csv,text/csv"
          leftSection={<IconFileSpreadsheet size={16} />}
          value={file}
          onChange={(f) => { setFile(f); reconcile.reset() }}
          clearable
        />
        <Button disabled={!file} loading={reconcile.isPending} onClick={() => file && reconcile.mutate(file)}>
          {t('reconcile.compare')}
        </Button>
      </Group>
      {result && <ReconcileResultView result={result} year={y} month={m} canAdd={canAdd} />}
    </Stack>
  )
}

function ReconcileResultView({ result, year, month, canAdd }: { result: ReconcileResult; year: number; month: number; canAdd: boolean }) {
  const { t } = useTranslation()
  const isMobile = useMediaQuery('(max-width: 47.99em)')
  const expected = result.bankOnly.filter(r => r.hint)
  const unexplained = result.bankOnly.filter(r => !r.hint)

  const signed = (cents: number, out: boolean) => out ? -cents : cents
  const addLink = (r: ReconcileBankRow) =>
    `/months/${year}/${month}/transactions?${new URLSearchParams({ amount: String(r.amountCents), date: r.date, description: r.name })}`
  const appLabel = (a: ReconcileAppItem) => a.description || a.category
  const kindLabel = (a: ReconcileAppItem) => t(`reconcile.kind.${a.kind}`)

  const bankList = (rows: ReconcileBankRow[], withAdd: boolean) => isMobile ? (
    <MobileList>
      {rows.map((r, i) => (
        <MobileListRow
          key={i}
          title={r.name}
          subtitle={[r.date, r.hint ? t(`reconcile.hint.${r.hint}`) : r.description].filter(Boolean).join(' · ')}
          trailing={
            <Stack gap={2} align="flex-end">
              <MoneyText cents={signed(r.amountCents, r.out)} />
              {withAdd && r.out && <Button component={Link} to={addLink(r)} size="compact-xs" variant="light">{t('reconcile.add')}</Button>}
            </Stack>
          }
        />
      ))}
    </MobileList>
  ) : (
    <Table>
      <Table.Thead>
        <Table.Tr>
          <Table.Th>{t('common.date')}</Table.Th>
          <Table.Th>{t('reconcile.bankName')}</Table.Th>
          <Table.Th>{t('reconcile.bankDescription')}</Table.Th>
          <Table.Th ta="right">{t('common.amount')}</Table.Th>
          <Table.Th />
        </Table.Tr>
      </Table.Thead>
      <Table.Tbody>
        {rows.map((r, i) => (
          <Table.Tr key={i}>
            <Table.Td style={{ whiteSpace: 'nowrap' }}>{r.date}</Table.Td>
            <Table.Td>{r.name}</Table.Td>
            <Table.Td><Text size="sm" c="dimmed" lineClamp={1}>{r.hint ? t(`reconcile.hint.${r.hint}`) : r.description}</Text></Table.Td>
            <Table.Td ta="right"><MoneyText cents={signed(r.amountCents, r.out)} /></Table.Td>
            <Table.Td>{withAdd && r.out && <Button component={Link} to={addLink(r)} size="xs" variant="subtle">{t('reconcile.add')}</Button>}</Table.Td>
          </Table.Tr>
        ))}
      </Table.Tbody>
    </Table>
  )

  return (
    <Stack gap="lg">
      <Group gap="xs">
        <Badge color="green" variant="light">{t('reconcile.matchedCount', { count: result.matched.length })}</Badge>
        <Badge color={unexplained.length ? 'red' : 'gray'} variant="light">{t('reconcile.bankOnlyCount', { count: unexplained.length })}</Badge>
        <Badge color={result.appOnly.length ? 'orange' : 'gray'} variant="light">{t('reconcile.appOnlyCount', { count: result.appOnly.length })}</Badge>
      </Group>
      <Text size="xs" c="dimmed">{t('reconcile.range', { from: result.from, to: result.to, outside: result.outsideMonth })}</Text>

      <Stack gap="xs">
        <Title order={4}>{t('reconcile.bankOnlyTitle')}</Title>
        <Text size="sm" c="dimmed">{t('reconcile.bankOnlyHelp')}</Text>
        {unexplained.length ? bankList(unexplained, canAdd) : <EmptyState message={t('reconcile.none')} />}
      </Stack>

      <Stack gap="xs">
        <Title order={4}>{t('reconcile.appOnlyTitle')}</Title>
        <Text size="sm" c="dimmed">{t('reconcile.appOnlyHelp')}</Text>
        {result.appOnly.length === 0 ? <EmptyState message={t('reconcile.none')} /> : isMobile ? (
          <MobileList>
            {result.appOnly.map(a => (
              <MobileListRow key={`${a.kind}-${a.id}`} title={appLabel(a)} subtitle={[a.date, kindLabel(a), a.description ? a.category : ''].filter(Boolean).join(' · ')}
                trailing={<MoneyText cents={signed(a.amountCents, a.out)} />} />
            ))}
          </MobileList>
        ) : (
          <Table>
            <Table.Thead>
              <Table.Tr>
                <Table.Th>{t('common.date')}</Table.Th>
                <Table.Th>{t('common.description')}</Table.Th>
                <Table.Th>{t('reconcile.kindHeader')}</Table.Th>
                <Table.Th ta="right">{t('common.amount')}</Table.Th>
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {result.appOnly.map(a => (
                <Table.Tr key={`${a.kind}-${a.id}`}>
                  <Table.Td style={{ whiteSpace: 'nowrap' }}>{a.date || '—'}</Table.Td>
                  <Table.Td>{appLabel(a)}{a.description && a.category ? <Text span size="xs" c="dimmed"> · {a.category}</Text> : null}</Table.Td>
                  <Table.Td>{kindLabel(a)}</Table.Td>
                  <Table.Td ta="right"><MoneyText cents={signed(a.amountCents, a.out)} /></Table.Td>
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
        )}
      </Stack>

      {expected.length > 0 && (
        <Stack gap="xs">
          <Title order={4}>{t('reconcile.expectedTitle')}</Title>
          <Text size="sm" c="dimmed">{t('reconcile.expectedHelp')}</Text>
          {bankList(expected, false)}
        </Stack>
      )}

      {result.matched.length > 0 && (
        <Stack gap="xs">
          <Title order={4}>{t('reconcile.matchedTitle')}</Title>
          {isMobile ? (
            <MobileList>
              {result.matched.map((p, i) => (
                <MobileListRow key={i} title={appLabel(p.app)}
                  subtitle={[p.bank.date, p.bank.name, p.dateDiffers ? t('reconcile.dateDiffers') : ''].filter(Boolean).join(' · ')}
                  trailing={<MoneyText cents={signed(p.bank.amountCents, p.bank.out)} />} />
              ))}
            </MobileList>
          ) : (
            <Table>
              <Table.Thead>
                <Table.Tr>
                  <Table.Th>{t('common.date')}</Table.Th>
                  <Table.Th>{t('reconcile.bankName')}</Table.Th>
                  <Table.Th>{t('reconcile.inApp')}</Table.Th>
                  <Table.Th ta="right">{t('common.amount')}</Table.Th>
                </Table.Tr>
              </Table.Thead>
              <Table.Tbody>
                {result.matched.map((p, i) => (
                  <Table.Tr key={i}>
                    <Table.Td style={{ whiteSpace: 'nowrap' }}>{p.bank.date}</Table.Td>
                    <Table.Td>{p.bank.name}</Table.Td>
                    <Table.Td>
                      {appLabel(p.app)} <Text span size="xs" c="dimmed">· {kindLabel(p.app)}</Text>
                      {p.dateDiffers && <Badge ml="xs" size="xs" color="orange" variant="light">{t('reconcile.dateDiffers')}</Badge>}
                    </Table.Td>
                    <Table.Td ta="right"><MoneyText cents={signed(p.bank.amountCents, p.bank.out)} /></Table.Td>
                  </Table.Tr>
                ))}
              </Table.Tbody>
            </Table>
          )}
        </Stack>
      )}
    </Stack>
  )
}
