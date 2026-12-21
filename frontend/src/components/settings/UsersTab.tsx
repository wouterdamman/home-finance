import { Badge, Button, Group, Stack, Table, Text } from '@mantine/core'
import { modals } from '@mantine/modals'
import { useMediaQuery } from '@mantine/hooks'
import { notifications } from '@mantine/notifications'
import { useTranslation } from 'react-i18next'
import { useMe } from '../../api/hooks/useMe'
import { useState } from 'react'
import { useUsers, useUpdateUserRole, useSetUserActive } from '../../api/hooks/useUsers'
import type { User } from '../../api/types'
import ReauthConfirmModal from '../ReauthConfirmModal'
import { getErrorMessage } from '../../api/client'
import MobileList, { MobileListRow } from '../mobile/MobileList'
import { ListSkeleton, LoadErrorAlert } from './common'

export default function UsersTab() {
  const { t } = useTranslation()
  const isMobile = useMediaQuery('(max-width: 47.99em)')
  const { data: me } = useMe()
  const { data: users, isLoading, isError, refetch } = useUsers()
  const updateRole = useUpdateUserRole()

  const setActive = useSetUserActive()
  // The user whose access is about to change, while the identity check runs.
  const [pending, setPending] = useState<User | null>(null)

  const activeModal = (
    <ReauthConfirmModal
      opened={pending !== null}
      onClose={() => setPending(null)}
      title={pending?.deactivatedAt ? t('settings.reactivateUser') : t('settings.deactivateUser')}
      warningText={t(pending?.deactivatedAt ? 'settings.reactivateUserConfirm' : 'settings.deactivateUserConfirm', { name: pending?.displayName || pending?.email || '' })}
      confirmLabel={pending?.deactivatedAt ? t('settings.reactivateUser') : t('settings.deactivateUser')}
      confirmColor={pending?.deactivatedAt ? 'green' : 'red'}
      loading={setActive.isPending}
      onConfirm={() => {
        if (!pending) return
        // A refusal is reported by the app-wide mutation error handler.
        setActive.mutate({ id: pending.id, active: !!pending.deactivatedAt }, { onSettled: () => setPending(null) })
      }}
    />
  )
  const activeButton = (u: User, size: string) => u.id === me?.id ? null : (
    <Button size={size} variant="subtle" color={u.deactivatedAt ? 'green' : 'red'} onClick={() => setPending(u)}>
      {u.deactivatedAt ? t('settings.reactivateUser') : t('settings.deactivateUser')}
    </Button>
  )
  const inactiveBadge = (u: User) => u.deactivatedAt ? <Badge color="red" variant="light" size="sm">{t('settings.deactivated')}</Badge> : null

  const roleLabel = (role: string) => role === 'admin' ? t('settings.roleAdmin') : t('settings.roleUser')

  const toggleRole = (u: { id: number; role: string; displayName: string; email: string }) => {
    const nextRole = u.role === 'admin' ? 'user' : 'admin'
    const applyChange = () => updateRole.mutate({ id: u.id, role: nextRole }, {
      onError: (err: unknown) => notifications.show({ color: 'red', title: t('common.error'), message: getErrorMessage(err, t('common.error')) }),
    })
    if (nextRole === 'user' && u.id === me?.id) {
      modals.openConfirmModal({
        title: t('settings.demoteSelfTitle'),
        children: <Text size="sm">{t('settings.demoteSelfConfirm')}</Text>,
        labels: { confirm: t('common.confirm'), cancel: t('common.cancel') },
        confirmProps: { color: 'red' },
        onConfirm: applyChange,
      })
      return
    }
    if (nextRole === 'admin') {
      modals.openConfirmModal({
        title: t('settings.promoteTitle'),
        children: <Text size="sm">{t('settings.promoteConfirm', { name: u.displayName || u.email })}</Text>,
        labels: { confirm: t('common.confirm'), cancel: t('common.cancel') },
        onConfirm: applyChange,
      })
      return
    }
    applyChange()
  }

  if (isLoading) return <ListSkeleton />
  if (isError) return <LoadErrorAlert onRetry={() => refetch()} />

  if (isMobile) {
    return (
      <>
        <MobileList>
          {(users ?? []).map(u => (
            <MobileListRow
              key={u.id}
              title={<>{u.displayName || u.email} <Badge color={u.role === 'admin' ? 'teal' : 'gray'} size="xs" ml={4}>{roleLabel(u.role)}</Badge></>}
              // The state goes first in the subtitle: a badge next to the name
              // is the first thing a narrow row cuts off.
              subtitle={u.deactivatedAt ? `${t('settings.deactivated')} · ${u.email}` : u.email}
              trailing={
                <Stack gap={4} align="flex-end">
                  <Button size="compact-xs" variant="light" loading={updateRole.isPending} onClick={() => toggleRole(u)}>
                    {u.role === 'admin' ? t('settings.demote') : t('settings.promote')}
                  </Button>
                  {activeButton(u, 'compact-xs')}
                </Stack>
              }
            />
          ))}
        </MobileList>
        {activeModal}
      </>
    )
  }

  return (
    <>
    <Table.ScrollContainer minWidth={560}>
      <Table>
        <Table.Thead>
          <Table.Tr>
            <Table.Th>{t('settings.name')}</Table.Th>
            <Table.Th>{t('settings.email')}</Table.Th>
            <Table.Th>{t('settings.role')}</Table.Th>
            <Table.Th />
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {(users ?? []).map(u => (
            <Table.Tr key={u.id} opacity={u.deactivatedAt ? 0.6 : 1}>
              <Table.Td>{u.displayName || '—'}</Table.Td>
              <Table.Td>{u.email}</Table.Td>
              <Table.Td><Group gap="xs"><Badge color={u.role === 'admin' ? 'teal' : 'gray'}>{roleLabel(u.role)}</Badge>{inactiveBadge(u)}</Group></Table.Td>
              <Table.Td>
                <Group gap="xs" wrap="nowrap">
                  <Button size="xs" variant="subtle" loading={updateRole.isPending} onClick={() => toggleRole(u)}>
                    {u.role === 'admin' ? t('settings.demote') : t('settings.promote')}
                  </Button>
                  {activeButton(u, 'xs')}
                </Group>
              </Table.Td>
            </Table.Tr>
          ))}
        </Table.Tbody>
      </Table>
    </Table.ScrollContainer>
    {activeModal}
    </>
  )
}
