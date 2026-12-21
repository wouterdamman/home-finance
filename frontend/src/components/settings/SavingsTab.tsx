import { useState } from 'react'
import { ActionIcon, Badge, Button, Card, Group, SimpleGrid, Stack, Text, TextInput, Title } from '@mantine/core'
import { notifications } from '@mantine/notifications'
import { IconBuildingBank, IconCheck, IconPencil, IconPigMoney, IconPlus, IconTrash, IconX } from '@tabler/icons-react'
import { useTranslation } from 'react-i18next'
import { useCategories, useKids, usePots } from '../../api/hooks/useSettings'
import {
  useCategoryDescriptionPresets, useCreateCategoryDescriptionPreset,
  useDeleteCategoryDescriptionPreset, useUpdateCategoryDescriptionPreset,
} from '../../api/hooks/useDescriptionSuggestions'
import { getErrorMessage } from '../../api/client'
import { ListSkeleton, LoadErrorAlert } from './common'

// Settings › Savings: everything about the month page's "savings deposits"
// section in one place: where deposits can go, and the external institutions,
// which are the (hidden, system) external-savings category's description
// presets.
export default function SavingsTab() {
  const { t } = useTranslation()
  const { data: categories, isLoading, isError, refetch } = useCategories()
  const { data: pots } = usePots()
  const { data: kids } = useKids()

  if (isLoading) return <ListSkeleton />
  if (isError || !categories) return <LoadErrorAlert onRetry={() => refetch()} />

  const externalId = categories.find(c => c.isExternalSavings)?.id ?? null

  const activePots = (pots ?? []).filter(p => !p.archivedAt)
  const activeKids = (kids ?? []).filter(k => !k.archivedAt)

  return (
    <Stack gap="lg">
      <Text c="dimmed" maw={760}>{t('savingsSettings.intro')}</Text>
      <SimpleGrid cols={{ base: 1, md: 2 }} spacing="lg">
        <Card withBorder radius="md" padding="lg">
          <Stack gap="md">
            <Group gap="sm" wrap="nowrap">
              <IconPigMoney size={24} aria-hidden="true" />
              <div>
                <Title order={4}>{t('savingsSettings.potsTitle')}</Title>
                <Text size="sm" c="dimmed">{t('savingsSettings.potsSubtitle')}</Text>
              </div>
            </Group>
            <Stack gap={6}>
              <Text size="sm" fw={500}>{t('savingsSettings.destinations')}</Text>
              <Text size="xs" c="dimmed" tt="uppercase">{t('settings.pots')}</Text>
              <Group gap={6}>
                {activePots.length === 0 && <Text size="sm" c="dimmed">—</Text>}
                {activePots.map(p => <Badge key={p.id} variant="default" size="lg" tt="none" fw={400}>{p.name}</Badge>)}
              </Group>
              <Text size="xs" c="dimmed" tt="uppercase" mt={4}>{t('savingsSettings.kids')}</Text>
              <Group gap={6}>
                {activeKids.length === 0 && <Text size="sm" c="dimmed">—</Text>}
                {activeKids.map(k => <Badge key={k.id} variant="default" size="lg" tt="none" fw={400}>{k.name}</Badge>)}
              </Group>
              <Text size="sm" c="dimmed">{t('savingsSettings.destinationsHint')}</Text>
            </Stack>
          </Stack>
        </Card>

        <Card withBorder radius="md" padding="lg">
          <Stack gap="md">
            <Group gap="sm" wrap="nowrap">
              <IconBuildingBank size={24} aria-hidden="true" />
              <div>
                <Title order={4}>{t('settings.externalSavings')}</Title>
                <Text size="sm" c="dimmed">{t('savingsSettings.externalSubtitle')}</Text>
              </div>
            </Group>
            {externalId && <Institutions categoryId={externalId} />}
          </Stack>
        </Card>
      </SimpleGrid>
    </Stack>
  )
}

// The external institutions (Goldrepublic, Bitvavo, …): add, rename, delete.
// Renaming changes new deposits only; booked ones keep the name they had.
function Institutions({ categoryId }: { categoryId: number }) {
  const { t } = useTranslation()
  const { data: presets } = useCategoryDescriptionPresets(categoryId)
  const create = useCreateCategoryDescriptionPreset(categoryId)
  const update = useUpdateCategoryDescriptionPreset(categoryId)
  const remove = useDeleteCategoryDescriptionPreset(categoryId)
  const [newName, setNewName] = useState('')
  const [editing, setEditing] = useState<number | null>(null)
  const [editName, setEditName] = useState('')
  const onError = (e: unknown) => notifications.show({ color: 'red', message: getErrorMessage(e, t('common.error')) })

  const add = () => {
    const name = newName.trim()
    if (!name) return
    create.mutate(name, { onSuccess: () => setNewName(''), onError })
  }
  const saveEdit = (id: number, sortOrder: number) => {
    const name = editName.trim()
    if (!name) return
    update.mutate({ id, description: name, sortOrder, target: null }, { onSuccess: () => setEditing(null), onError })
  }

  return (
    <Stack gap="xs">
      <Text size="sm" fw={500}>{t('savingsSettings.institutions')}</Text>
      {(presets ?? []).length === 0 && <Text size="sm" c="dimmed">{t('savingsSettings.noInstitutions')}</Text>}
      {(presets ?? []).map(p => editing === p.id ? (
        <Group key={p.id} gap="xs" wrap="nowrap">
          <TextInput
            style={{ flex: 1 }}
            aria-label={t('savingsSettings.renameLabel', { name: p.description })}
            value={editName}
            onChange={e => setEditName(e.currentTarget.value)}
            onKeyDown={e => { if (e.key === 'Enter') saveEdit(p.id, p.sortOrder); if (e.key === 'Escape') setEditing(null) }}
            autoFocus
          />
          <ActionIcon variant="filled" size="lg" aria-label={t('common.save')} onClick={() => saveEdit(p.id, p.sortOrder)} loading={update.isPending}>
            <IconCheck size={16} />
          </ActionIcon>
          <ActionIcon variant="subtle" color="gray" size="lg" aria-label={t('common.cancel')} onClick={() => setEditing(null)}>
            <IconX size={16} />
          </ActionIcon>
        </Group>
      ) : (
        <Group key={p.id} gap="xs" wrap="nowrap">
          <Text style={{ flex: 1 }}>{p.description}</Text>
          <ActionIcon variant="subtle" color="gray" size="lg" aria-label={t('savingsSettings.renameLabel', { name: p.description })}
            onClick={() => { setEditing(p.id); setEditName(p.description) }}>
            <IconPencil size={16} />
          </ActionIcon>
          <ActionIcon variant="subtle" color="red" size="lg" aria-label={t('savingsSettings.deleteLabel', { name: p.description })}
            onClick={() => remove.mutate(p.id, { onError })}>
            <IconTrash size={16} />
          </ActionIcon>
        </Group>
      ))}
      <Group gap="xs" wrap="nowrap" mt={4}>
        <TextInput
          style={{ flex: 1 }}
          aria-label={t('savingsSettings.newInstitution')}
          placeholder={t('savingsSettings.newInstitutionPlaceholder')}
          value={newName}
          onChange={e => setNewName(e.currentTarget.value)}
          onKeyDown={e => { if (e.key === 'Enter') add() }}
        />
        <Button variant="default" leftSection={<IconPlus size={14} />} onClick={add} loading={create.isPending} disabled={!newName.trim()}>
          {t('common.add')}
        </Button>
      </Group>
      <Text size="sm" c="dimmed">{t('savingsSettings.renameHint')}</Text>
    </Stack>
  )
}
