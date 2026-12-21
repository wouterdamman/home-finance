import { useState } from 'react'
import { ActionIcon, Badge, Button, Group, Stack, Table, TextInput } from '@mantine/core'
import { useMediaQuery } from '@mantine/hooks'
import { IconPlus, IconSearch, IconX } from '@tabler/icons-react'
import { useTranslation } from 'react-i18next'
import { useAllKids, useCreateKid, useUpdateKid, useArchiveKid } from '../../api/hooks/useSettings'
import EmptyState from '../EmptyState'
import MobileList, { MobileListRow } from '../mobile/MobileList'
import BottomSheet from '../mobile/BottomSheet'
import { SortableTh, SortMenu, cmp } from './SortControls'
import { ListSkeleton, LoadErrorAlert } from './common'
import { useEditableListState } from './useEditableListState'
import EntityAddForm from './EntityAddForm'

// Kids are master data like pots: a name, and an archive that the server
// refuses while either savings sub-account still holds money. Failed saves
// are reported by the app-wide mutation error notification.
export default function KidsTab() {
  const { t } = useTranslation()
  const isMobile = useMediaQuery('(max-width: 47.99em)')
  const { data, isLoading, isError, refetch } = useAllKids()
  const create = useCreateKid()
  const update = useUpdateKid()
  const archive = useArchiveKid()
  const [editName, setEditName] = useState('')
  const [newName, setNewName] = useState('')

  const { search, setSearch, sort, onSort, editing, setEditing, addOpened, openAdd, closeAdd, rows } =
    useEditableListState({
      data,
      initialSort: { key: 'name' as const, dir: 'asc' },
      matches: (kid, q) => kid.name.toLowerCase().includes(q.toLowerCase()),
      compare: (a, b) => cmp(a.name, b.name),
    })

  const handleCreate = () => {
    if (!newName.trim()) return
    create.mutate(
      { name: newName.trim(), sortOrder: data?.length ?? 0 },
      { onSuccess: () => { setNewName(''); closeAdd() } },
    )
  }

  const startEdit = (kid: { id: number; name: string }) => {
    setEditing(kid.id)
    setEditName(kid.name)
  }

  const saveEdit = (kid: { id: number; sortOrder: number }) => {
    if (!editName.trim()) return
    update.mutate(
      { id: kid.id, name: editName.trim(), sortOrder: kid.sortOrder },
      { onSuccess: () => setEditing(null) },
    )
  }

  const addForm = (
    <EntityAddForm
      opened={addOpened}
      onClose={closeAdd}
      isMobile={isMobile}
      disabled={!newName.trim()}
      loading={create.isPending}
      onSubmit={handleCreate}
    >
      <TextInput label={t('settings.name')} value={newName} onChange={e => setNewName(e.target.value)} />
    </EntityAddForm>
  )

  if (isLoading) return <ListSkeleton />
  if (isError) return <LoadErrorAlert onRetry={() => refetch()} />

  const archivedBadge = <Badge size="xs" color="gray" ml="xs">{t('settings.archived')}</Badge>

  if (isMobile) {
    const editingKid = rows.find(k => k.id === editing)
    return (
      <Stack gap="sm">
        <TextInput
          placeholder={t('common.search')}
          leftSection={<IconSearch size={14} />}
          value={search}
          onChange={e => setSearch(e.target.value)}
        />
        <Group justify="space-between">
          <SortMenu sort={sort} onSort={onSort} options={[{ key: 'name', label: t('settings.name') }]} />
          <ActionIcon variant="filled" aria-label={t('common.add')} onClick={openAdd}><IconPlus size={16} /></ActionIcon>
        </Group>
        {rows.length === 0 ? (
          <EmptyState message={t('settings.noKids')} />
        ) : (
          <MobileList>
            {rows.map(kid => (
              <MobileListRow
                key={kid.id}
                title={<>{kid.name} {kid.archivedAt && archivedBadge}</>}
                chevron
                onClick={() => startEdit(kid)}
              />
            ))}
          </MobileList>
        )}

        <BottomSheet opened={editing !== null} onClose={() => setEditing(null)} title={t('common.edit')}>
          {editingKid && (
            <>
              <TextInput label={t('settings.name')} value={editName} onChange={e => setEditName(e.target.value)} />
              <Group grow>
                <Button onClick={() => saveEdit(editingKid)} loading={update.isPending} disabled={!editName.trim()}>{t('common.save')}</Button>
                <Button
                  color={editingKid.archivedAt ? 'green' : 'red'}
                  variant="light"
                  loading={archive.isPending}
                  onClick={() => archive.mutate(editingKid.id, { onSuccess: () => setEditing(null) })}
                >
                  {editingKid.archivedAt ? t('settings.restore') : t('common.archive')}
                </Button>
              </Group>
            </>
          )}
        </BottomSheet>

        {addForm}
      </Stack>
    )
  }

  return (
    <Stack>
      <Group justify="space-between">
        <TextInput
          placeholder={t('common.search')}
          leftSection={<IconSearch size={14} />}
          value={search}
          onChange={e => setSearch(e.target.value)}
          w={260}
        />
        <Button leftSection={<IconPlus size={14} />} onClick={openAdd}>{t('common.add')}</Button>
      </Group>
      {rows.length === 0 ? (
        <EmptyState message={t('settings.noKids')} />
      ) : (
        <Table.ScrollContainer minWidth={420}>
          <Table>
            <Table.Thead>
              <Table.Tr>
                <SortableTh label={t('settings.name')} sortKey="name" sort={sort} onSort={onSort} />
                <Table.Th />
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {rows.map(kid => (
                <Table.Tr key={kid.id} opacity={kid.archivedAt ? 0.5 : 1}>
                  {editing === kid.id ? (
                    <>
                      <Table.Td><TextInput size="xs" value={editName} onChange={e => setEditName(e.target.value)} /></Table.Td>
                      <Table.Td>
                        <Group gap="xs">
                          <Button size="xs" loading={update.isPending} disabled={!editName.trim()} onClick={() => saveEdit(kid)}>{t('common.ok')}</Button>
                          <Button size="xs" variant="subtle" aria-label={t('common.cancel')} onClick={() => setEditing(null)}><IconX size={14} /></Button>
                        </Group>
                      </Table.Td>
                    </>
                  ) : (
                    <>
                      <Table.Td>{kid.name} {kid.archivedAt && archivedBadge}</Table.Td>
                      <Table.Td>
                        <Group gap="xs">
                          <Button size="xs" variant="subtle" onClick={() => startEdit(kid)}>{t('common.edit')}</Button>
                          <Button size="xs" variant="subtle" color={kid.archivedAt ? 'green' : 'red'} onClick={() => archive.mutate(kid.id)}>
                            {kid.archivedAt ? t('settings.restore') : t('common.archive')}
                          </Button>
                        </Group>
                      </Table.Td>
                    </>
                  )}
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
        </Table.ScrollContainer>
      )}
      {addForm}
    </Stack>
  )
}
