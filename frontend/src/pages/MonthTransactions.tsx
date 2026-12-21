import { useState, useRef, useMemo } from 'react'
import { useParams, useSearchParams, Link } from 'react-router-dom'
import {
  Title, Text, Group, Tabs, Skeleton, Alert, Table,
  NumberInput, ActionIcon, Stack, Button, Autocomplete, TextInput, SegmentedControl, Tooltip, Modal, Box,
} from '@mantine/core'
import { useMediaQuery } from '@mantine/hooks'
import { modals } from '@mantine/modals'
import DateInput from '../components/DateInput'
import { IconTrash, IconPencil, IconCheck, IconX, IconCircleCheck, IconArrowBackUp } from '@tabler/icons-react'
import { useTranslation } from 'react-i18next'
import EmptyState from '../components/EmptyState'
import dayjs from 'dayjs'
import { useYearSummary, useMonthOverview } from '../api/hooks/usePeriods'
import { useTransactions, useCreateTransaction, useUpdateTransaction, useDeleteTransaction, useMarkTransactionPaid, useMarkTransactionExpected } from '../api/hooks/useTransactions'
import { useCategoryDescriptionPresets } from '../api/hooks/useDescriptionSuggestions'
import { isSavingsCategory, useCategories, usePots, useKids } from '../api/hooks/useSettings'
import MoneyText from '../components/MoneyText'
import ExpectedNote from '../components/month/ExpectedNote'
import SettleForm from '../components/SettleForm'
import { parseToCents } from '../lib/money'
import { defaultEntryDate } from '../lib/defaultEntryDate'
import MobileList, { MobileListRow } from '../components/mobile/MobileList'
import BottomSheet from '../components/mobile/BottomSheet'
import TxStatusBadge, { isExpected } from '../components/TxStatusBadge'
import DestinationPicker, { DestinationChip, DestinationText } from '../components/DestinationPicker'
import { resolveDefaultDestination, toDestination } from '../lib/transactionDestination'
import type { Destination, Transaction } from '../api/types'

function parseCents(v: number | string): number {
  return parseToCents(String(v)) ?? 0
}

export default function MonthTransactions() {
  const { year, month } = useParams<{ year: string; month: string }>()
  const [searchParams] = useSearchParams()
  const { t } = useTranslation()
  const y = Number(year)
  const m = Number(month)

  const summary = useYearSummary(y)
  const monthData = summary.data?.months?.find((mo) => mo.month === m)
  const periodId = monthData?.periodId

  const overviewQuery = useMonthOverview(periodId)
  const overview = overviewQuery.data
  const { data: categories } = useCategories()

  if (summary.isLoading || overviewQuery.isLoading) return <Skeleton h={400} />
  if (summary.error || overviewQuery.error) return <Alert color="red">{t('common.error')}</Alert>
  if (!overview || !periodId) return (
    <Alert color="yellow">
      {t('month.notFound')} <Text component={Link} to={`/years/${y}`} c="blue">{t('common.back')}</Text>
    </Alert>
  )

  const isClosed = overview.period.status === 'closed'
  // A label-only tracked line has no category, so it can't key a tab or scope
  // the ?categoryId= query — only reachable via import, never via the UI.
  // The savings categories are booked in the month page's savings section.
  const savingsCategoryIds = new Set((categories ?? []).filter(isSavingsCategory).map(c => c.id))
  const itemizedLines = overview.budgetLines.filter(
    (bl): bl is typeof bl & { categoryId: number } => bl.tracksTransactions && bl.categoryId != null && !savingsCategoryIds.has(bl.categoryId),
  )
  const defaultCatId = itemizedLines[0]?.categoryId ?? 0
  const categoryParam = searchParams.get('category')
  const initialCatId = itemizedLines.some(bl => String(bl.categoryId) === categoryParam)
    ? categoryParam!
    : String(defaultCatId)
  // The reconcile page links here to add a bank row the month is missing; the
  // add form of whichever category tab is opened starts from those values.
  const prefill: Prefill | undefined = searchParams.get('amount')
    ? { amountCents: Number(searchParams.get('amount')), date: searchParams.get('date'), description: searchParams.get('description') ?? '' }
    : undefined
  const categoryById = new Map((categories ?? []).map(c => [c.id, c.name] as const))
  const budgetLineLabel = (bl: typeof itemizedLines[number]) =>
    bl.label ?? (bl.categoryId != null ? categoryById.get(bl.categoryId) : undefined) ?? '—'

  return (
    <Stack gap="md">
      <Group>
        <Text component={Link} to={`/months/${y}/${m}`} c="blue" size="sm">← {t('month.overviewLink')}</Text>
        <Title order={2}>{t('month.transactionsTitle', { month: m, year: y })}</Title>
      </Group>

      {itemizedLines.length === 0 ? (
        <EmptyState message={t('month.noTrackedCategories')} />
      ) : (
        <Tabs defaultValue={initialCatId} keepMounted={false}>
          <Tabs.List>
            {itemizedLines.map(bl => (
              <Tabs.Tab key={bl.id} value={String(bl.categoryId)}>
                {budgetLineLabel(bl)}
                <Text span size="xs" c="dimmed" ml="xs">
                  (<MoneyText span cents={bl.effectiveCents} />)
                </Text>
              </Tabs.Tab>
            ))}
          </Tabs.List>

          {itemizedLines.map(bl => (
            <Tabs.Panel key={bl.id} value={String(bl.categoryId)} pt="md">
              <CategoryTab
                periodId={periodId}
                defaultDate={defaultEntryDate(y, m)}
                prefill={prefill}
                categoryId={bl.categoryId}
                isClosed={isClosed}
              />
            </Tabs.Panel>
          ))}
        </Tabs>
      )}
    </Stack>
  )
}

interface Prefill { amountCents: number; date: string | null; description: string }

function CategoryTab({ periodId, categoryId, isClosed, defaultDate, prefill }: { periodId: number; categoryId: number; isClosed: boolean; defaultDate: string; prefill?: Prefill }) {
  const { t } = useTranslation()
  const isMobile = useMediaQuery('(max-width: 47.99em)', undefined, { getInitialValueInEffect: false })
  const { data: txs, isLoading } = useTransactions(periodId, categoryId)
  const { data: descPresets } = useCategoryDescriptionPresets(categoryId)
  const { data: categories } = useCategories()
  const { data: pots } = usePots()
  const { data: kids } = useKids()
  const category = categories?.find(c => c.id === categoryId)
  const createTx = useCreateTransaction(periodId)
  const updateTx = useUpdateTransaction(periodId)
  const deleteTx = useDeleteTransaction(periodId)
  const markPaidTx = useMarkTransactionPaid(periodId)
  const markExpectedTx = useMarkTransactionExpected(periodId)

  const [desc, setDesc] = useState(prefill?.description ?? '')
  const [amount, setAmount] = useState<number | string>(prefill && Number.isFinite(prefill.amountCents) ? prefill.amountCents / 100 : '')
  const [txDate, setTxDate] = useState<string | null>(prefill?.date ?? defaultDate)
  const [newStatus, setNewStatus] = useState<'expected' | 'paid'>('paid')
  // Until the user picks a destination by hand, the add form follows the
  // description (preset target, else the category's savings pot).
  const [destinationOverride, setDestinationOverride] = useState<{ value: Destination | null } | null>(null)
  const [dateSheetOpen, setDateSheetOpen] = useState(false)
  const amountRef = useRef<HTMLInputElement>(null)
  const [editingTxId, setEditingTxId] = useState<number | null>(null)
  const [editAmount, setEditAmount] = useState<number | string>('')
  const [editDesc, setEditDesc] = useState('')
  const [editDate, setEditDate] = useState<string | null>(null)
  const [editDestination, setEditDestination] = useState<Destination | null>(null)
  const [settleTxId, setSettleTxId] = useState<number | null>(null)
  const [settleAmount, setSettleAmount] = useState<number | string>('')
  const [settleDate, setSettleDate] = useState<string | null>(null)

  const descriptionData = useMemo(() => (descPresets ?? []).map((p) => p.description), [descPresets])
  const statusOptions: { value: 'paid' | 'expected'; label: string }[] = [
    { value: 'paid', label: t('tx.status.paid') },
    { value: 'expected', label: t('tx.status.expected') },
  ]

  // Like the month's totals, only settled rows count; expected ones are noted apart.
  const total = (txs ?? []).filter(tx => tx.status === 'paid').reduce((sum, tx) => sum + tx.amountCents, 0)
  const expectedTotal = (txs ?? []).filter(tx => tx.status === 'expected').reduce((sum, tx) => sum + tx.amountCents, 0)
  const sortedTxs = [...(txs ?? [])].sort((a, b) => (b.txDate ?? '').localeCompare(a.txDate ?? ''))

  const defaultDestination = resolveDefaultDestination(desc, descPresets ?? [], category, pots ?? [], kids ?? [])
  const addDestination = destinationOverride ? destinationOverride.value : defaultDestination
  const changeAddDestination = (value: Destination | null) => setDestinationOverride({ value })

  const handleAdd = () => {
    const cents = parseCents(amount)
    if (!cents) return
    createTx.mutate({ categoryId, amountCents: cents, description: desc, txDate: txDate ?? undefined, status: newStatus, destination: addDestination }, {
      onSuccess: () => { setDesc(''); setAmount(''); setNewStatus('paid'); setDestinationOverride(null) }
    })
  }

  const startEditTx = (tx: Transaction) => {
    setEditingTxId(tx.id)
    setEditAmount(tx.amountCents / 100)
    setEditDesc(tx.description)
    setEditDate(tx.txDate ?? null)
    setEditDestination(toDestination(tx.destination))
  }

  const saveEditTx = () => {
    const tx = (txs ?? []).find(t => t.id === editingTxId)
    if (!tx) return
    updateTx.mutate(
      { id: tx.id, amountCents: parseCents(editAmount), description: editDesc, txDate: editDate ?? undefined, destination: editDestination },
      { onSuccess: () => setEditingTxId(null) }
    )
  }

  const startSettleTx = (tx: { id: number; amountCents: number }) => {
    setSettleTxId(tx.id)
    setSettleAmount(tx.amountCents / 100)
    setSettleDate(defaultDate)
  }

  const saveSettleTx = () => {
    if (settleTxId === null) return
    markPaidTx.mutate(
      { id: settleTxId, txDate: settleDate ?? defaultDate, amountCents: parseCents(settleAmount) },
      { onSuccess: () => setSettleTxId(null) }
    )
  }

  const confirmDeleteTx = (tx: Transaction) => modals.openConfirmModal({
    title: t('common.delete'),
    children: (
      <Stack gap="xs">
        <Text size="sm">{t('month.deleteTransactionConfirm', { description: tx.description || '—' })}</Text>
        {tx.destination && <Text size="sm" c="dimmed">{t('tx.deleteLinkedConfirm')}</Text>}
      </Stack>
    ),
    labels: { confirm: t('common.delete'), cancel: t('common.cancel') },
    confirmProps: { color: 'red' },
    onConfirm: () => deleteTx.mutate(tx.id),
  })

  if (isLoading) return <Skeleton h={200} />

  const settleForm = (
    <SettleForm
      dateLabel={t('tx.paidDate')}
      submitLabel={t('tx.markPaid')}
      date={settleDate}
      onDateChange={setSettleDate}
      amount={settleAmount}
      onAmountChange={setSettleAmount}
      loading={markPaidTx.isPending}
      onSubmit={saveSettleTx}
    />
  )

  if (isMobile) {
    return (
      <Stack gap="sm">
        {!isClosed && (
          <Stack gap="xs">
            <SegmentedControl
              size="xs"
              fullWidth
              value={newStatus}
              onChange={v => setNewStatus(v === 'expected' ? 'expected' : 'paid')}
              data={statusOptions}
            />
            <Group gap="xs" wrap="nowrap">
              <Button variant="light" size="sm" onClick={() => setDateSheetOpen(true)}>
                {dayjs(txDate).format('DD-MM')}
              </Button>
              <Autocomplete
                placeholder={t('common.description')}
                value={desc}
                onChange={setDesc}
                data={descriptionData}
                onKeyDown={e => { if (e.key === 'Enter') amountRef.current?.focus() }}
                style={{ flex: 1 }}
              />
            </Group>
            <DestinationPicker size="xs" value={addDestination} onChange={changeAddDestination} pots={pots ?? []} kids={kids ?? []} />
            <Group gap="xs" wrap="nowrap">
              <NumberInput
                ref={amountRef}
                placeholder="0,00"
                value={amount}
                onChange={setAmount}
                decimalSeparator=","
                decimalScale={2}
                prefix="€ "
                hideControls
                style={{ flex: 1 }}
                onKeyDown={e => { if (e.key === 'Enter') handleAdd() }}
              />
              <ActionIcon size="lg" variant="filled" aria-label={t('common.add')} loading={createTx.isPending} onClick={handleAdd}>+</ActionIcon>
            </Group>
          </Stack>
        )}

        {sortedTxs.length === 0 ? (
          <EmptyState message={t('month.noTransactions')} />
        ) : (
          <MobileList>
            {sortedTxs.map(tx => {
              const expected = isExpected(tx.status)
              return (
                <MobileListRow
                  key={tx.id}
                  title={tx.description || '—'}
                  subtitle={tx.txDate || tx.destination ? (
                    <>
                      {tx.txDate ? dayjs(tx.txDate).format('DD-MM-YYYY') : ''}
                      {tx.txDate && tx.destination ? ' · ' : ''}
                      <DestinationText destination={tx.destination} />
                    </>
                  ) : undefined}
                  trailing={
                    <Group gap={4} wrap="nowrap" justify="flex-end">
                      <Stack gap={2} align="flex-end">
                        <MoneyText cents={tx.amountCents} fw={600} />
                        <TxStatusBadge status={tx.status} />
                      </Stack>
                      {!isClosed && (expected ? (
                        <ActionIcon
                          size="lg"
                          variant="subtle"
                          color="green"
                          aria-label={t('tx.markPaid')}
                          onClick={e => { e.stopPropagation(); startSettleTx(tx) }}
                        >
                          <IconCircleCheck size={20} />
                        </ActionIcon>
                      ) : (
                        <ActionIcon
                          size="lg"
                          variant="subtle"
                          aria-label={t('tx.markExpected')}
                         
                          onClick={() => markExpectedTx.mutate(tx.id)}
                        >
                          <IconArrowBackUp size={20} />
                        </ActionIcon>
                      ))}
                    </Group>
                  }
                  chevron={!isClosed && expected}
                  onClick={!isClosed && expected ? () => startEditTx(tx) : undefined}
                  swipeAction={!isClosed ? {
                    label: <IconTrash size={18} />,
                    destructive: true,
                    onTrigger: () => confirmDeleteTx(tx),
                  } : undefined}
                />
              )
            })}
          </MobileList>
        )}

        <Group justify="space-between" px="xs">
          <Text fw={700} size="sm">{t('common.total')}</Text>
          <Stack gap={0} align="flex-end"><MoneyText cents={total} fw={700} /><ExpectedNote cents={expectedTotal} /></Stack>
        </Group>

        <BottomSheet opened={dateSheetOpen} onClose={() => setDateSheetOpen(false)} title={t('common.date')}>
          <DateInput
            value={txDate}
            onChange={(v) => { setTxDate(v); setDateSheetOpen(false) }}
            valueFormat="DD-MM-YYYY"
          />
        </BottomSheet>

        <BottomSheet opened={editingTxId !== null} onClose={() => setEditingTxId(null)} title={t('common.edit')}>
          <DateInput
            label={t('common.date')}
            value={editDate}
            onChange={setEditDate}
            valueFormat="DD-MM-YYYY"
          />
          <TextInput
            label={t('common.description')}
            value={editDesc}
            onChange={e => setEditDesc(e.currentTarget.value)}
          />
          <NumberInput
            label={t('common.amount')}
            value={editAmount}
            onChange={setEditAmount}
            decimalSeparator=","
            decimalScale={2}
            prefix="€ "
            hideControls
          />
          <DestinationPicker value={editDestination} onChange={setEditDestination} pots={pots ?? []} kids={kids ?? []} />
          <Button loading={updateTx.isPending} onClick={saveEditTx}>{t('common.save')}</Button>
        </BottomSheet>

        <BottomSheet opened={settleTxId !== null} onClose={() => setSettleTxId(null)} title={t('tx.markPaid')}>
          {settleForm}
        </BottomSheet>
      </Stack>
    )
  }

  return (
    <Stack gap="sm">
      {!isClosed && (
        <Group gap="xs" align="flex-end">
          <DateInput
            value={txDate}
            onChange={setTxDate}
            valueFormat="DD-MM-YYYY"
            label={t('common.date')}
            w={140}
          />
          <Autocomplete
            label={t('common.description')}
            value={desc}
            onChange={setDesc}
            data={descriptionData}
            onKeyDown={e => { if (e.key === 'Enter') amountRef.current?.focus() }}
            flex={1}
          />
          <Box pb={6}>
            <DestinationChip value={addDestination} onChange={changeAddDestination} pots={pots ?? []} kids={kids ?? []} />
          </Box>
          <NumberInput
            ref={amountRef}
            label={t('common.amount')}
            placeholder="0,00"
            value={amount}
            onChange={setAmount}
            decimalSeparator=","
            decimalScale={2}
            prefix="€ "
            hideControls
            w={140}
            onKeyDown={e => { if (e.key === 'Enter') handleAdd() }}
          />
          <SegmentedControl
            size="xs"
            value={newStatus}
            onChange={v => setNewStatus(v === 'expected' ? 'expected' : 'paid')}
            data={statusOptions}
          />
          <Button aria-label={t('common.add')} onClick={handleAdd} loading={createTx.isPending}>+</Button>
        </Group>
      )}

      <Table.ScrollContainer minWidth={420}>
      <Table>
        <Table.Thead>
          <Table.Tr>
            <Table.Th>{t('common.date')}</Table.Th>
            <Table.Th>{t('common.description')}</Table.Th>
            <Table.Th ta="right">{t('common.amount')}</Table.Th>
            {!isClosed && <Table.Th w={40} />}
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {sortedTxs.length === 0 && (
            <Table.Tr>
              <Table.Td colSpan={isClosed ? 3 : 4}>
                <EmptyState message={t('month.noTransactions')} />
              </Table.Td>
            </Table.Tr>
          )}
          {sortedTxs.map(tx => {
            const expected = isExpected(tx.status)
            const isEditing = editingTxId === tx.id
            return (
              <Table.Tr key={tx.id}>
                <Table.Td>
                  {isEditing ? (
                    <DateInput
                      size="xs"
                      value={editDate}
                      onChange={setEditDate}
                      valueFormat="DD-MM-YYYY"
                      w={130}
                    />
                  ) : (
                    <Text size="sm" c={tx.txDate ? undefined : 'dimmed'}>
                      {tx.txDate ? dayjs(tx.txDate).format('DD-MM-YYYY') : '—'}
                    </Text>
                  )}
                </Table.Td>
                <Table.Td>
                  {isEditing ? (
                    <Group gap="xs" wrap="nowrap">
                      <TextInput
                        size="xs"
                        value={editDesc}
                        onChange={e => setEditDesc(e.currentTarget.value)}
                      />
                      <DestinationChip value={editDestination} onChange={setEditDestination} pots={pots ?? []} kids={kids ?? []} />
                    </Group>
                  ) : (
                    <Group gap="xs">
                      {tx.description}
                      <TxStatusBadge status={tx.status} />
                      <DestinationText destination={tx.destination} />
                    </Group>
                  )}
                </Table.Td>
                <Table.Td ta="right">
                  {isEditing ? (
                    <Group justify="flex-end" wrap="nowrap" gap={4}>
                      <NumberInput
                        size="xs"
                        value={editAmount}
                        onChange={setEditAmount}
                        decimalSeparator=","
                        decimalScale={2}
                        prefix="€ "
                        hideControls
                        w={110}
                        autoFocus
                      />
                      <ActionIcon size="sm" color="green" variant="subtle" aria-label={t('common.save')} loading={updateTx.isPending} onClick={saveEditTx}><IconCheck size={14} /></ActionIcon>
                      <ActionIcon size="sm" variant="subtle" aria-label={t('common.cancel')} onClick={() => setEditingTxId(null)}><IconX size={14} /></ActionIcon>
                    </Group>
                  ) : (
                    <MoneyText cents={tx.amountCents} />
                  )}
                </Table.Td>
                {!isClosed && (
                  <Table.Td>
                    {!isEditing && (
                      <Group gap={4} wrap="nowrap">
                        {expected ? (
                          <>
                            <ActionIcon size="sm" variant="subtle" aria-label={t('common.edit')} onClick={() => startEditTx(tx)}><IconPencil size={14} /></ActionIcon>
                            <Tooltip label={t('tx.markPaid')}>
                              <ActionIcon size="sm" color="green" variant="subtle" aria-label={t('tx.markPaid')} onClick={() => startSettleTx(tx)}><IconCircleCheck size={14} /></ActionIcon>
                            </Tooltip>
                          </>
                        ) : (
                          <>
                          <Box w={22} aria-hidden />
                          <Tooltip label={t('tx.markExpected')}>
                            <ActionIcon size="sm" variant="subtle" aria-label={t('tx.markExpected')} onClick={() => markExpectedTx.mutate(tx.id)}><IconArrowBackUp size={14} /></ActionIcon>
                          </Tooltip>
                          </>
                        )}
                        <ActionIcon color="red" size="sm" variant="subtle" aria-label={t('common.delete')} onClick={() => confirmDeleteTx(tx)}><IconTrash size={14} /></ActionIcon>
                      </Group>
                    )}
                  </Table.Td>
                )}
              </Table.Tr>
            )
          })}
        </Table.Tbody>
        <Table.Tfoot>
          <Table.Tr fw={700}>
            <Table.Td />
            <Table.Td>{t('common.total')}</Table.Td>
            <Table.Td ta="right"><MoneyText cents={total} /><ExpectedNote cents={expectedTotal} fw={400} /></Table.Td>
          </Table.Tr>
        </Table.Tfoot>
      </Table>
      </Table.ScrollContainer>

      <Modal opened={settleTxId !== null} onClose={() => setSettleTxId(null)} title={t('tx.markPaid')}>
        <Stack gap="sm">{settleForm}</Stack>
      </Modal>
    </Stack>
  )
}
