import { Link } from 'react-router-dom'
import { Title, SimpleGrid, Paper, Group, Text, Skeleton, Alert, Progress, Stack, ActionIcon, Tooltip } from '@mantine/core'
import { useMediaQuery } from '@mantine/hooks'
import { useTranslation } from 'react-i18next'
import dayjs from 'dayjs'
import { IconPigMoney, IconChartLine } from '@tabler/icons-react'
import { usePotBalances } from '../api/hooks/useSettings'
import MoneyText from '../components/MoneyText'
import EmptyState from '../components/EmptyState'

export default function Pots() {
  const { t } = useTranslation()
  const isMobile = useMediaQuery('(max-width: 47.99em)')
  const { data, isLoading, error } = usePotBalances()
  // Carryover pots always net to zero (surplus passes through to next
  // month's income) — they aren't a savings goal, so they don't belong here.
  const savingsPots = (data ?? []).filter((p) => p.kind !== 'carryover')
  const totalSaved = savingsPots.reduce((sum, p) => sum + p.balanceCents, 0)

  if (isLoading) return <Skeleton h={200} mt="md" />
  if (error) return <Alert color="red">{t('common.error')}</Alert>

  const cardStyle = { background: 'var(--hf-surface)', borderColor: 'var(--hf-border)', borderRadius: 14 }

  return (
    <Stack gap="lg" maw={1240}>
      <Group justify="space-between">
        <Title order={1} fz={{ base: 22, sm: 28 }} style={{ letterSpacing: '-0.02em' }}>{t('pots.title')}</Title>
        {isMobile && (
          <Tooltip label={t('nav.trends')}>
            <ActionIcon component={Link} to="/trends" variant="default" size={44} radius="md" aria-label={t('nav.trends')}>
              <IconChartLine size={20} />
            </ActionIcon>
          </Tooltip>
        )}
      </Group>
      {savingsPots.length > 0 && (
        <Paper withBorder p="md" style={cardStyle}>
          <Text fz={13} c="var(--hf-text2)">{t('pots.totalSavedLabel', { count: savingsPots.length })}</Text>
          <MoneyText cents={totalSaved} fz={{ base: 28, sm: 32 }} fw={700} style={{ letterSpacing: '-0.01em' }} />
        </Paper>
      )}
      {savingsPots.length === 0 && (
        <EmptyState message={t('pots.noEntries')} icon={<IconPigMoney size={22} />} />
      )}
      <SimpleGrid cols={{ base: 1, sm: 2, md: 3 }}>
        {savingsPots.map((p) => {
          const hasTarget = p.targetCents != null && p.targetCents > 0
          const progress = hasTarget ? Math.max(0, (p.balanceCents / p.targetCents!) * 100) : null
          return (
            <Paper key={p.potId} component={Link} to={`/pots/${p.potId}`} p="md" withBorder style={{ ...cardStyle, textDecoration: 'none', color: 'inherit' }}>
              <Stack gap="xs">
                <Group justify="space-between" align="baseline" wrap="nowrap">
                  <Text fw={600} fz={15}>{p.name}</Text>
                  <MoneyText cents={p.balanceCents} fz={20} fw={700} />
                </Group>
                {hasTarget && (
                  <>
                    <Progress value={Math.min(100, progress!)} size={8} radius="xl" color="var(--hf-chart-income)" bg="var(--hf-elevated)" aria-label={`${p.name}: ${Math.floor(progress!)}%`} />
                    <Group justify="space-between" wrap="nowrap">
                      <Text size="xs" c="var(--hf-text2)">
                        {t('pots.targetProgress', { percent: Math.floor(progress!) })}
                        {' · '}
                        <MoneyText cents={p.targetCents!} size="xs" span />
                      </Text>
                      {p.targetDate && <Text size="xs" c="var(--hf-text2)">{dayjs(p.targetDate).format('DD-MM-YYYY')}</Text>}
                    </Group>
                  </>
                )}
              </Stack>
            </Paper>
          )
        })}
      </SimpleGrid>
    </Stack>
  )
}
