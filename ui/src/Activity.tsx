import { useEffect, useRef, useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { Banner } from './yads/components/Banner'
import { captureFailure } from './capture-failure'
import { Link } from './yads/components/Link'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Skeleton } from './yads/components/Skeleton'
import { Heading, Text } from './yads/components/Text'
import { Select } from './yads/components/Select'
import { NotificationDelivery } from './NotificationDelivery'
import { formatDateTime } from './format'
import { readActivity, readActivityPage, type ActivityEntry } from './controller'
import { useResource } from './useResource'

const backupNotices: Record<string, string> = {
  backup_sealed: 'Backup sealed',
  backup_unconfirmed: 'Backup not confirmed',
  backup_interrupted: 'Backup interrupted',
  scheduled_backup_sealed: 'Scheduled backup sealed',
  scheduled_backup_unconfirmed: 'Scheduled backup not confirmed',
  scheduled_backup_skipped: 'Scheduled backup skipped',
  backup_stale: 'Scheduled backups stale',
  backup_exported: 'Encrypted backup downloaded',
  archive_quarantined: 'Backup moved to quarantine',
  archive_returned: 'Backup returned from quarantine',
  archive_retired: 'Missing backup retired',
  quarantine_deleted: 'Quarantined backup deleted',
  archive_protection_changed: 'Archive protection changed',
  rescue_stage_approved: 'Quick Rescue staging approved',
  rescue_stage_failed: 'Quick Rescue staging failed',
  recovery_receipt_recorded: 'Recovery evidence recorded',
}

const labels: Record<string, string> = {
  ...backupNotices,
  release_update_available: 'Pangolin update available',
  release_check_unavailable: 'Automatic Pangolin release check unavailable',
  settings_updated: 'Settings updated',
  host_added: 'VPS added',
  host_updated: 'VPS updated',
  host_deleted: 'VPS removed from inventory',
  domain_added: 'Domain mapping added',
  domain_updated: 'Domain mapping updated',
  domain_deleted: 'Domain mapping removed',
  rehearsal_saved: 'DNS move draft saved',
  pangolin_upgrade_started: 'Pangolin update started',
  pangolin_upgrade_finished: 'Pangolin update finished',
  migration_started: 'VPS move started',
  migration_finished: 'VPS move finished',
  host_prerequisites_missing: 'Backup VPS is missing prerequisites',
  cutover_approved: 'Cutover approval recorded',
  schedule_paused: 'Scheduled backups paused',
  schedule_resumed: 'Scheduled backups resumed',
  schedule_cadence_changed: 'Backup schedule cadence updated',
  notification_test: 'Test notification triggered',
  controller_started: 'Controller started',
  vault_verified: 'Vault integrity checked',
}

function eventDetail(action: string, subject?: string) {
  const failure = (action === 'backup_unconfirmed' || action === 'scheduled_backup_unconfirmed') ? captureFailure(subject) : undefined
  if (failure) return `${failure.message} ${failure.next}`
  switch (action) {
    case 'scheduled_backup_sealed':
    case 'backup_sealed':
      return 'Encrypted archive saved. Restore not tested.'
    case 'scheduled_backup_unconfirmed':
    case 'backup_unconfirmed':
    case 'backup_interrupted':
      return 'Check the vault before trying again.'
    case 'scheduled_backup_skipped':
    case 'backup_stale':
      return 'Check the schedule and the last sealed backup.'
    case 'release_update_available':
      return 'A newer stable release was detected. No updates were applied.'
    case 'release_check_unavailable':
      return 'Open Updates to check the latest result.'
    case 'pangolin_upgrade_finished':
      return 'Open Updates to see the result and any recovery steps.'
    case 'migration_finished':
      return 'Open VPS migration to see the result and any steps that remain.'
    case 'host_prerequisites_missing':
      return 'The next backup will fail until the missing software is installed.'
  }
}

function eventTarget(action: string) {
  if (Object.hasOwn(backupNotices, action) || action.startsWith('schedule_')) {
    return { href: '#backups', label: 'View Backups' }
  }
  if (action === 'release_update_available' || action === 'release_check_unavailable') {
    return { href: '#updates', label: 'View Updates' }
  }
  if (action.startsWith('pangolin_upgrade_')) return { href: '#updates', label: 'View Updates' }
  if (action.startsWith('migration_')) return { href: '#rehearsal', label: 'View VPS migration' }
  if (action.startsWith('host_')) return { href: '#hosts/vps', label: 'View VPS hosts' }
  if (action.startsWith('domain_')) return { href: '#hosts/domains', label: 'View domains' }
  if (action === 'settings_updated') return { href: '#settings', label: 'View Settings' }
  if (action === 'rehearsal_saved' || action === 'cutover_approved') {
    return { href: '#rehearsal', label: 'View DNS move plan' }
  }
}

export function ActivityEvents({ entries, compact = false }: { entries: ActivityEntry[]; compact?: boolean }) {
  const visible = compact ? entries.slice(0, 3) : entries
  return (
    <ol className="divide-y divide-surface-border">
      {visible.map(entry => {
        const known = Object.hasOwn(labels, entry.action)
        const label = known ? labels[entry.action] : compact ? 'Controller event' : entry.action
        const target = known && eventTarget(entry.action)
        const detail = eventDetail(entry.action, entry.subject)
        const reason = captureFailure(entry.subject) && entry.action.endsWith('backup_unconfirmed')
        return (
          <li key={entry.id} className="flex flex-col gap-1 py-3 first:pt-0 last:pb-0">
            <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
              {compact && target ? <Link href={target.href}>{label}</Link> : (
                <Text className="wrap-anywhere" weight="semibold">
                  {label}{!compact && entry.subject && !reason ? ` — ${entry.subject}` : ''}
                </Text>
              )}
              <Text color="subtle" size="sm"><time dateTime={entry.at}>{formatDateTime(entry.at)}</time></Text>
            </div>
            {!compact && target && (
              <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
                {detail && <Text color="subtle">{detail}</Text>}
                <Link href={target.href}>{target.label}</Link>
              </div>
            )}
          </li>
        )
      })}
    </ol>
  )
}

export function RecentActivity() {
  const { data, error, loading, refresh } = useResource(signal => readActivity(signal, { limit: 3 }))
  return (
    <Card padding={4} className="gap-3 sm:p-6" role="region" aria-labelledby="recent-activity-heading">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <Heading id="recent-activity-heading" level={2} size="lg">Recent activity</Heading>
        <Link href="#activity">View activity</Link>
      </div>
      {loading && <div role="status">
        <span className="sr-only">Loading recent activity</span>
        <Skeleton className="h-5 w-40 max-w-full" />
      </div>}
      {error && <div className="flex flex-wrap items-center justify-between gap-2">
        <Text role="status">Couldn’t load recent activity.</Text>
        <Button appearance="secondary" onClick={refresh}>Retry activity</Button>
      </div>}
      {data?.length === 0 && <Text color="subtle">No activity yet.</Text>}
      {data && data.length > 0 && <ActivityEvents compact entries={data} />}
    </Card>
  )
}

export function Activity() {
  const [generation, setGeneration] = useState(0)
  const [filter, setFilter] = useState('')
  const [state, setState] = useState<{ entries?: ActivityEntry[]; hasMore: boolean; error: boolean; loading: boolean; loadingOlder: boolean }>({
    hasMore: false, error: false, loading: true, loadingOlder: false,
  })
  const { entries, hasMore, error, loading, loadingOlder } = state
  const pageSignal = useRef<AbortSignal | null>(null)

  useEffect(() => {
    const controller = new AbortController()
    pageSignal.current = controller.signal
    readActivityPage(controller.signal, { action: filter || undefined, limit: 50 }).then(
      page => {
        if (controller.signal.aborted) return
        // Older controllers may ignore the action parameter. Never present
        // an unfiltered page as the complete results for the selected event.
        if (filter && page.entries.some(entry => entry.action !== filter)) {
          setState(previous => ({ ...previous, error: true, loading: false, loadingOlder: false }))
          return
        }
        setState({ entries: page.entries, hasMore: Boolean(page.nextBefore), error: false, loading: false, loadingOlder: false })
      },
      () => {
        if (!controller.signal.aborted) {
          setState(previous => ({ ...previous, error: true, loading: false, loadingOlder: false }))
        }
      },
    )
    return () => controller.abort()
  }, [generation, filter])

  function retry() {
    setState(previous => ({ ...previous, loading: true, error: false, loadingOlder: false }))
    setGeneration(value => value + 1)
  }

  async function loadOlder() {
    const signal = pageSignal.current
    const oldest = entries?.at(-1)
    if (!signal || !oldest || loading || loadingOlder) return
    setState(previous => ({ ...previous, loadingOlder: true, error: false }))
    try {
      const older = await readActivityPage(signal, { action: filter || undefined, before: oldest.id, limit: 50 })
      if (signal.aborted) return
      if (older.entries.some(entry => entry.id >= oldest.id || (filter && entry.action !== filter))) {
        throw new Error('Invalid activity page')
      }
      setState(previous => ({
        entries: [...(previous.entries ?? []), ...older.entries],
        hasMore: Boolean(older.nextBefore),
        error: false,
        loading: false,
        loadingOlder: false,
      }))
    } catch {
      if (!signal.aborted) setState(previous => ({ ...previous, error: true, loadingOlder: false }))
    }
  }

  return (
    <section className="flex flex-col gap-4" aria-labelledby="activity-heading">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <Heading id="activity-heading" level={2} size="xl">Controller activity</Heading>
          <Text color="subtle">Review changes, backup outcomes and release checks.</Text>
        </div>
        <Button startIcon={RefreshCw} appearance="secondary" disabled={loading} onClick={retry}>
          {loading ? 'Refreshing…' : error ? 'Retry' : 'Refresh'}
        </Button>
      </div>
      <Link href="#settings/notifications">Set up or manage notifications</Link>
      <NotificationDelivery key={generation} labelEvent={event => Object.hasOwn(labels, event) ? labels[event] : undefined} />
      <Card padding={4} className="gap-3 sm:p-6">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <Heading level={3} size="base">Event history</Heading>
          <Select
            aria-label="Filter activity by type" placeholder="All activity"
            className="min-w-0 max-w-full pointer-coarse:min-h-11 sm:w-80"
            value={filter}
            onValueChange={value => {
              if (typeof value !== 'string' || value === filter) return
              setFilter(value)
              setState({ hasMore: false, loading: true, loadingOlder: false, error: false })
            }}
          >
            <Select.Item value="">All activity</Select.Item>
            {Object.entries(labels).map(([action, text]) => (
              <Select.Item key={action} value={action}>{text}</Select.Item>
            ))}
          </Select>
        </div>
        <span className="sr-only" role="status">{loading ? 'Loading controller activity' : ''}</span>
        {error && (
          <Banner type="danger" title="Couldn’t load activity">
            {entries ? 'Showing the last retrieved entries.' : filter ? 'Retry or select All activity to see the full history.' : 'Check the connection and retry.'}
          </Banner>
        )}
        {loading && !entries && <Skeleton className="h-6 w-full" />}
        {entries?.length === 0 && (
          <div>
            <Heading level={4} size="base">{filter ? 'No matching activity' : 'No activity yet'}</Heading>
            <Text color="subtle">{filter ? 'Select another event type or choose All activity.' : 'Changes recorded by this controller will appear here.'}</Text>
          </div>
        )}
        {entries && entries.length > 0 && <ActivityEvents entries={entries} />}
        {hasMore && (
          <div>
            <Button type="button" appearance="secondary" disabled={loadingOlder || loading} onClick={() => { void loadOlder() }}>
              {loadingOlder ? 'Loading older activity…' : 'Load older activity'}
            </Button>
          </div>
        )}
      </Card>
    </section>
  )
}
