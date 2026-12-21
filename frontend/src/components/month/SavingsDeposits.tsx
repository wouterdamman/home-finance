import { useState } from 'react'
import { ActionIcon, Button, Checkbox, Group, Modal, NumberInput, Paper, SegmentedControl, Select, Stack, Table, Text, TextInput, Title, Tooltip } from '@mantine/core'
import DateInput from '../DateInput'
import { modals } from '@mantine/modals'
import { notifications } from '@mantine/notifications'
import { IconCircleCheck, IconPlus, IconRepeat, IconTrash } from '@tabler/icons-react'
import { useTranslation } from 'react-i18next'
import dayjs from 'dayjs'
import { useCreateSavingsDeposit } from '../../api/hooks/usePeriods'
import type { CreateSavingsDepositInput } from '../../api/hooks/usePeriods'
import { useDeleteTransaction, useMarkTransactionPaid } from '../../api/hooks/useTransactions'
import { useCategoryDescriptionPresets } from '../../api/hooks/useDescriptionSuggestions'
import { getErrorMessage } from '../../api/client'
import type { SavingsDeposit } from '../../api/types'
import { parseToCents } from '../../lib/money'
import MoneyText from '../MoneyText'
import ExpectedNote from './ExpectedNote'
import TxStatusBadge from '../TxStatusBadge'
import SettleForm from '../SettleForm'
import MobileList, { MobileListRow } from '../mobile/MobileList'
import BottomSheet from '../mobile/BottomSheet'

type TargetGroup = { group: string; items: { value: string; label: string }[] }

interface Props {
  periodId: number
  isClosed: boolean
  isMobile: boolean
  deposits: SavingsDeposit[]
  totalCents: number
  // Expected deposits: listed, but not in totalCents until paid.
  expectedCents: number
  // Pots and kids, grouped like the withdrawal source picker ('pot:<id>' / 'kid:<id>').
  targetData: TargetGroup[]
  // The external-savings category; its description presets are the institutions.
  externalCategoryId: number | null
  defaultDate: string
  cardStyle: React.CSSProperties
}

const parseCents = (v: number | string): number => parseToCents(String(v)) ?? 0

// "Stortingen spaargeld": the mirror of the withdrawals card, and the only
// place savings are booked. Each row is a transaction in one of the hidden
// savings categories, so it counts as an expense of the month and, once paid
// with a pot or kid destination, lands there.
export default function SavingsDeposits({ periodId, isClosed, isMobile, deposits, totalCents, expectedCents, targetData: potKidData, externalCategoryId, defaultDate, cardStyle }: Props) {
  const { t } = useTranslation()
  const [target, setTarget] = useState<string | null>(null)
  const [owner, setOwner] = useState<'ours' | 'theirs'>('ours')
  const [amount, setAmount] = useState<number | string>('')
  const [description, setDescription] = useState('')
  const [date, setDate] = useState<string | null>(null)
  const [repeats, setRepeats] = useState(false)
  const [sheetOpen, setSheetOpen] = useState(false)
  const [settleId, setSettleId] = useState<number | null>(null)
  const [settleAmount, setSettleAmount] = useState<number | string>('')
  const [settleDate, setSettleDate] = useState<string | null>(null)
  const createDeposit = useCreateSavingsDeposit(periodId)
  const deleteTx = useDeleteTransaction(periodId)
  const markPaid = useMarkTransactionPaid(periodId)
  const { data: institutions } = useCategoryDescriptionPresets(externalCategoryId ?? 0)
  const externalItems = externalCategoryId ? (institutions ?? []).map(p => ({ value: `ext:${p.description}`, label: p.description })) : []
  const targetData = externalItems.length > 0
    ? [...potKidData, { group: t('month.groupExternal'), items: externalItems }]
    : potKidData

  // A picked institution can be renamed or removed meanwhile; fall back then.
  const targetExists = target != null && targetData.some(g => g.items.some(i => i.value === target))
  const effectiveTarget = (targetExists ? target : null) ?? targetData[0]?.items[0]?.value ?? null
  const selected = !effectiveTarget ? null
    : effectiveTarget.startsWith('ext:') ? { kind: 'external' as const, id: 0, name: effectiveTarget.slice(4) }
    : { kind: effectiveTarget.startsWith('kid:') ? 'kid' as const : 'pot' as const, id: Number(effectiveTarget.split(':')[1]), name: '' }
  const entryDate = date ?? defaultDate
  const canAdd = !!selected && parseCents(amount) > 0 && !!entryDate
  const onError = (err: unknown) => notifications.show({ color: 'red', message: getErrorMessage(err, t('common.error')) })

  const handleAdd = () => {
    if (!selected) return
    const cents = parseCents(amount)
    if (cents <= 0) {
      notifications.show({ color: 'red', message: t('pots.amountRequired') })
      return
    }
    const common = { amountCents: cents, description, entryDate, status: 'paid' as const, repeats }
    const body: CreateSavingsDepositInput = selected.kind === 'external'
      ? { external: selected.name, ...common }
      : selected.kind === 'kid'
        ? { kidId: selected.id, owner, ...common }
        : { potId: selected.id, ...common }
    createDeposit.mutate(body, {
      onSuccess: () => { setAmount(''); setDescription(''); setRepeats(false); setSheetOpen(false) },
      onError,
    })
  }

  // 'other' is a savings row without a destination, booked before this
  // section existed: its description is all it has.
  const label = (d: SavingsDeposit) =>
    d.kind === 'external' || d.kind === 'other' ? d.description
    : d.kind === 'kid'
      ? `${d.kidName ?? ''} (${d.owner === 'theirs' ? t('kids.theirs') : t('kids.ours')})`
      : (d.potName ?? '')
  // An external row's description is its institution, already shown as label.
  const note = (d: SavingsDeposit) => (d.kind === 'external' || d.kind === 'other' ? '' : d.description)
  const isExternal = selected?.kind === 'external'


  const handleDelete = (d: SavingsDeposit) => modals.openConfirmModal({
    title: t('month.savingsDeposits'),
    children: <Text size="sm">{t('month.deleteDepositConfirm')}</Text>,
    labels: { confirm: t('common.delete'), cancel: t('common.cancel') },
    confirmProps: { color: 'red' },
    onConfirm: () => deleteTx.mutate(d.id, { onError }),
  })
  // Settling asks for the real date and amount, like the transactions page:
  // the deposit lands in the pot on this date, and a copied-forward deposit
  // only carries the first of the month as a placeholder.
  const startSettle = (d: SavingsDeposit) => {
    setSettleId(d.id)
    setSettleAmount(d.amountCents / 100)
    setSettleDate(defaultDate)
  }
  const saveSettle = () => {
    if (settleId === null) return
    markPaid.mutate(
      { id: settleId, txDate: settleDate ?? defaultDate, amountCents: parseCents(settleAmount) },
      { onSuccess: () => setSettleId(null), onError },
    )
  }
  const settleForm = (
    <SettleForm
      dateLabel={t('tx.paidDate')}
      submitLabel={t('tx.markPaid')}
      date={settleDate}
      onDateChange={setSettleDate}
      amount={settleAmount}
      onAmountChange={setSettleAmount}
      loading={markPaid.isPending}
      onSubmit={saveSettle}
    />
  )

  const ownerControl = selected?.kind === 'kid' && (
    <SegmentedControl
      size="sm"
      value={owner}
      onChange={(v) => setOwner(v as 'ours' | 'theirs')}
      data={[
        { label: t('kids.ours'), value: 'ours' },
        { label: t('kids.theirs'), value: 'theirs' },
      ]}
    />
  )
  const repeatsControl = (
    <Tooltip label={t('month.depositRepeatsHint')}>
      <Checkbox label={t('month.depositRepeats')} checked={repeats} onChange={(e) => setRepeats(e.currentTarget.checked)} />
    </Tooltip>
  )
  const subtitle = (d: SavingsDeposit) => [d.entryDate ? dayjs(d.entryDate).format('DD-MM-YYYY') : '', note(d)].filter(Boolean).join(' · ')

  if (isMobile) {
    return (
      <Stack gap="xs">
        <Text fw={600} size="sm">{t('month.savingsDeposits')}</Text>
        <MobileList>
          {deposits.map(d => (
            <MobileListRow
              key={d.id}
              title={label(d)}
              subtitle={subtitle(d)}
              leftSection={d.repeats ? <IconRepeat size={14} aria-label={t('month.depositRepeats')} /> : undefined}
              trailing={(
                <Group gap={6} wrap="nowrap">
                  <TxStatusBadge status={d.status} />
                  <MoneyText cents={d.amountCents} fw={600} />
                </Group>
              )}
              onClick={!isClosed && d.status === 'expected' ? () => startSettle(d) : undefined}
              swipeAction={!isClosed ? {
                label: <IconTrash size={18} />,
                destructive: true,
                onTrigger: () => handleDelete(d),
              } : undefined}
            />
          ))}
          {!isClosed && (
            <MobileListRow title={t('month.addDeposit')} leftSection={<IconPlus size={16} />} onClick={() => setSheetOpen(true)} />
          )}
        </MobileList>
        {deposits.length === 0 && <Text size="sm" c="dimmed" px="xs">{t('month.noDeposits')}</Text>}
        <Group justify="space-between" px="xs">
          <Text fw={700} size="sm">{t('month.totalDeposits')}</Text>
          <Stack gap={0} align="flex-end"><MoneyText cents={totalCents} fw={700} /><ExpectedNote cents={expectedCents} /></Stack>
        </Group>

        <BottomSheet opened={sheetOpen} onClose={() => setSheetOpen(false)} title={t('month.addDeposit')}>
          <Select label={t('month.depositTarget')} data={targetData} value={effectiveTarget} onChange={setTarget} allowDeselect={false} />
          {ownerControl}
          <DateInput label={t('common.date')} value={entryDate} onChange={setDate} valueFormat="DD-MM-YYYY" />
          {!isExternal && <TextInput label={t('pots.description')} value={description} onChange={(e) => setDescription(e.target.value)} />}
          <NumberInput label={t('common.amount')} value={amount} onChange={setAmount} decimalSeparator="," decimalScale={2} prefix="€ " hideControls placeholder="0,00" />
          {repeatsControl}
          <Button disabled={!canAdd} loading={createDeposit.isPending} onClick={handleAdd}>{t('common.add')}</Button>
        </BottomSheet>
        <BottomSheet opened={settleId !== null} onClose={() => setSettleId(null)} title={t('tx.markPaid')}>
          {settleForm}
        </BottomSheet>
      </Stack>
    )
  }

  return (
    <Paper p="md" withBorder style={cardStyle}>
      <Title order={4} mb="sm">{t('month.savingsDeposits')}</Title>
      {deposits.length === 0 ? (
        <Text size="sm" c="dimmed">{t('month.noDeposits')}</Text>
      ) : (
        <Table.ScrollContainer minWidth={420}>
          <Table>
            <Table.Tbody>
              {deposits.map(d => (
                <Table.Tr key={d.id}>
                  <Table.Td><Text size="sm">{d.entryDate ? dayjs(d.entryDate).format('DD-MM-YYYY') : ''}</Text></Table.Td>
                  <Table.Td>
                    <Group gap={6} wrap="nowrap">
                      <Text size="sm">{label(d)}</Text>
                      {d.repeats && (
                        <Tooltip label={t('month.depositRepeats')}><IconRepeat size={14} aria-label={t('month.depositRepeats')} /></Tooltip>
                      )}
                    </Group>
                  </Table.Td>
                  <Table.Td><Text size="sm" c="dimmed">{note(d)}</Text></Table.Td>
                  <Table.Td><TxStatusBadge status={d.status} /></Table.Td>
                  <Table.Td ta="right"><MoneyText cents={d.amountCents} /></Table.Td>
                  {!isClosed && (
                    <Table.Td w={72}>
                      <Group gap={4} wrap="nowrap" justify="flex-end">
                        {d.status === 'expected' && (
                          <Tooltip label={t('tx.markPaid')}>
                            <ActionIcon size="sm" color="green" variant="subtle" aria-label={t('tx.markPaid')} onClick={() => startSettle(d)}><IconCircleCheck size={14} /></ActionIcon>
                          </Tooltip>
                        )}
                        <ActionIcon color="red" size="sm" variant="subtle" aria-label={t('common.delete')} onClick={() => handleDelete(d)}><IconTrash size={14} /></ActionIcon>
                      </Group>
                    </Table.Td>
                  )}
                </Table.Tr>
              ))}
            </Table.Tbody>
            <Table.Tfoot>
              <Table.Tr fw={700}>
                <Table.Td colSpan={4}>{t('month.totalDeposits')}</Table.Td>
                <Table.Td ta="right"><MoneyText cents={totalCents} /><ExpectedNote cents={expectedCents} fw={400} /></Table.Td>
                {!isClosed && <Table.Td w={72} />}
              </Table.Tr>
            </Table.Tfoot>
          </Table>
        </Table.ScrollContainer>
      )}
      {!isClosed && (
        <Group align="flex-end" gap="xs" mt="md" wrap="wrap">
          <Select size="sm" label={t('month.depositTarget')} data={targetData} value={effectiveTarget} onChange={setTarget} allowDeselect={false} w={200} />
          {ownerControl}
          <DateInput size="sm" label={t('common.date')} value={entryDate} onChange={setDate} valueFormat="DD-MM-YYYY" w={140} />
          {!isExternal && <TextInput size="sm" label={t('pots.description')} value={description} onChange={(e) => setDescription(e.target.value)} flex={1} miw={160} />}
          <NumberInput size="sm" label={t('common.amount')} value={amount} onChange={setAmount} decimalSeparator="," decimalScale={2} prefix="€ " hideControls placeholder="0,00" w={140} />
          {repeatsControl}
          <Button size="sm" disabled={!canAdd} loading={createDeposit.isPending} onClick={handleAdd}>{t('month.addDeposit')}</Button>
        </Group>
      )}
      <Modal opened={settleId !== null} onClose={() => setSettleId(null)} title={t('tx.markPaid')}>
        <Stack gap="sm">{settleForm}</Stack>
      </Modal>
    </Paper>
  )
}
