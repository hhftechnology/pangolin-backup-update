import { useEffect, useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Link } from './yads/components/Link'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Skeleton } from './yads/components/Skeleton'
import { Heading, Text } from './yads/components/Text'
import { focusRing } from './yads/lib/focus'
import { isRecord, triggerNotificationTest } from './api'
import { formatDateTime } from './format'
import { readActivityPage, type ActivityEntry } from './controller'

const backupNotices: Record<string, string> = {
  backup_sealed: 'Backup sealed',
  backup_unconfirmed: 'Backup not confirmed',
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
  rescue_stage_approved: 'Quick Rescue staging completed',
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
  cutover_approved: 'Cutover approval recorded',
  schedule_paused: 'Scheduled backups paused',
  schedule_resumed: 'Scheduled backups resumed',
  schedule_cadence_changed: 'Backup schedule cadence updated',
  notification_test: 'Test notification triggered',
  controller_started: 'Controller started',
  vault_verified: 'Vault integrity checked',
}

const selectClass = 'min-h-10 rounded-input border border-input-border bg-input-background px-2 ' + focusRing.join(' ')

const deliveryLabels = {
  off: 'Off',
  none: 'No deliveries attempted',
  unconfirmed: 'Delivery not confirmed',
  delivered: 'Receiver acknowledged delivery',
} as const

type Delivery = {
  outcome: keyof typeof deliveryLabels
  event?: string
  eventAt?: string
  pending?: number
}

async function readDelivery(signal: AbortSignal): Promise<Delivery> {
  const response = await fetch('/api/v1/notification-status', {
    signal: AbortSignal.any([signal, AbortSignal.timeout(8000)]), credentials: 'same-origin',
    cache: 'no-store', headers: { Accept: 'application/json' },
  })
  const data: unknown = response.ok ? await response.json() : null
  if (!isRecord(data) || typeof data.outcome !== 'string' || !Object.hasOwn(deliveryLabels, data.outcome)) {
    throw new Error('Invalid notification status')
  }
  const outcome = data.outcome as keyof typeof deliveryLabels
  const pending = typeof data.pending === 'number' && Number.isSafeInteger(data.pending) && data.pending >= 0 ? data.pending : undefined
  if (outcome === 'off' || outcome === 'none') return pending !== undefined ? { outcome, pending } : { outcome }
  if (typeof data.event === 'string' && Object.hasOwn(labels, data.event) &&
    typeof data.eventAt === 'string' && data.eventAt.length <= 40 && Number.isFinite(Date.parse(data.eventAt))) {
    return { outcome, event: data.event, eventAt: data.eventAt, ...(pending !== undefined ? { pending } : {}) }
  }
  return pending !== undefined ? { outcome, pending } : { outcome }
}

function NotificationDelivery({ generation, onSent }: { generation: number; onSent: () => void }) {
  const [delivery, setDelivery] = useState<Delivery | 'unavailable'>()
  const [testing, setTesting] = useState(false)
  const [testMessage, setTestMessage] = useState<{ type: 'success' | 'danger'; text: string }>()
  useEffect(() => {
    const controller = new AbortController()
    readDelivery(controller.signal).then(
      next => { if (!controller.signal.aborted) setDelivery(next) },
      () => { if (!controller.signal.aborted) setDelivery('unavailable') },
    )
    return () => controller.abort()
  }, [generation])

  async function sendTest() {
    if (testing) return
    setTesting(true)
    setTestMessage(undefined)
    try {
      await triggerNotificationTest()
      setTestMessage({ type: 'success', text: 'Test notification queued or sent. Refreshing status…' })
      onSent()
    } catch (err) {
      setTestMessage({ type: 'danger', text: err instanceof Error ? err.message : 'Test notification failed.' })
    } finally {
      setTesting(false)
    }
  }

  return <Card className="gap-2">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <Heading level={3} id="notification-delivery" size="base">External notifications</Heading>
      {delivery && delivery !== 'unavailable' && delivery.outcome !== 'off' && (
        <Button type="button" appearance="secondary" disabled={testing} onClick={() => { void sendTest() }}>
          {testing ? 'Sending test…' : 'Send test notification'}
        </Button>
      )}
    </div>
    {testMessage && <Banner type={testMessage.type} title={testMessage.text} />}
    <div role="status" aria-labelledby="notification-delivery" className="flex flex-col items-start gap-2">
      {!delivery ? <Text color="subtle">Checking delivery status…</Text> :
        delivery === 'unavailable' ? <Text>Could not read notification delivery status.</Text> : <>
          <div className="flex flex-wrap items-center gap-2">
            <Badge>{deliveryLabels[delivery.outcome]}</Badge>
            {delivery.pending !== undefined && delivery.pending > 0 && (
              <Badge>{delivery.pending} queued for retry</Badge>
            )}
          </div>
          {delivery.outcome === 'off' && <Text color="subtle">Activity stays on this controller.</Text>}
          {delivery.outcome === 'none' && <Text color="subtle">Only new supported events are sent after enrollment.</Text>}
          {delivery.event && delivery.eventAt && <Text color="subtle">
            Last attempted event: {labels[delivery.event] ?? delivery.event}. The event was recorded{' '}
            <time dateTime={delivery.eventAt}>{formatDateTime(delivery.eventAt)}</time>.
          </Text>}
          {delivery.outcome === 'unconfirmed' && <Text color="subtle">
            {delivery.pending && delivery.pending > 0
              ? `This attempt may not have reached the receiver. ${delivery.pending} queued delivery attempt(s) remain in retry backoff.`
              : 'This attempt may not have reached the receiver. It is not retried automatically.'}
          </Text>}
          {delivery.outcome === 'delivered' && <Text color="subtle">Acknowledgment does not confirm downstream delivery or processing.</Text>}
        </>}
    </div>
  </Card>
}

export function Activity() {
  const [generation, setGeneration] = useState(0)
  const [filter, setFilter] = useState('')
  const [state, setState] = useState<{ entries?: ActivityEntry[]; hasMore: boolean; error: boolean; loading: boolean; loadingOlder: boolean }>({
    hasMore: false, error: false, loading: true, loadingOlder: false,
  })
  const { entries, hasMore, error, loading, loadingOlder } = state

  useEffect(() => {
    const controller = new AbortController()
    readActivityPage(controller.signal, { action: filter || undefined, limit: 50 }).then(
      page => { if (!controller.signal.aborted) setState({ entries: page.entries, hasMore: Boolean(page.nextBefore), error: false, loading: false, loadingOlder: false }) },
      () => {
        if (!controller.signal.aborted) {
          setState(previous => ({ ...previous, error: true, loading: false, loadingOlder: false }))
        }
      },
    )
    return () => controller.abort()
  }, [generation, filter])

  function retry() {
    setState(previous => ({ ...previous, loading: true, error: false }))
    setGeneration(value => value + 1)
  }

  async function loadOlder() {
    if (!entries?.length || loadingOlder) return
    const oldest = entries[entries.length - 1]
    if (!oldest) return
    setState(previous => ({ ...previous, loadingOlder: true, error: false }))
    const controller = new AbortController()
    try {
      const older = await readActivityPage(controller.signal, { action: filter || undefined, before: oldest.id, limit: 50 })
      setState(previous => ({
        entries: [...(previous.entries ?? []), ...older.entries],
        hasMore: Boolean(older.nextBefore),
        error: false,
        loading: false,
        loadingOlder: false,
      }))
    } catch {
      setState(previous => ({ ...previous, error: true, loadingOlder: false }))
    }
  }

  return (
    <section className="flex max-w-200 flex-col gap-4" aria-labelledby="activity-heading">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <Heading id="activity-heading" level={2} size="lg">Controller activity</Heading>
          <Text color="subtle">Changes, backup outcomes, and release checks recorded by this controller.</Text>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <label className="inline-flex items-center gap-2">
            <span className="sr-only">Filter activity by type</span>
            <select
              className={selectClass}
              aria-label="Filter activity by type"
              value={filter}
              onChange={event => {
                setFilter(event.target.value)
                setState(previous => ({ ...previous, loading: true, error: false }))
              }}
            >
              <option value="">All activity</option>
              {Object.entries(labels).map(([action, text]) => (
                <option key={action} value={action}>{text}</option>
              ))}
            </select>
          </label>
          <Button startIcon={RefreshCw} appearance="secondary" disabled={loading} onClick={retry}>
            {loading ? 'Refreshing…' : error ? 'Retry' : 'Refresh'}
          </Button>
        </div>
      </div>
      <NotificationDelivery generation={generation} onSent={retry} />
      <span className="sr-only" role="status">{loading ? 'Loading controller activity' : ''}</span>
      {error && (
        <Banner type="danger" title="Couldn’t load activity">
          {entries ? 'Showing the last retrieved entries.' : 'Check the connection and retry.'}
        </Banner>
      )}
      {loading && !entries && <Card aria-hidden="true"><Skeleton className="h-5 w-32" /><Skeleton className="h-4 w-48" /></Card>}
      {entries?.length === 0 && (
        <Card>
          <Heading level={3} size="base">No activity yet</Heading>
          <Text color="subtle">Changes recorded by this controller will appear here.</Text>
        </Card>
      )}
      {entries && entries.length > 0 && (
        <>
          <ol className="flex flex-col gap-2">
            {entries.map(entry => (
              <li key={entry.id}>
                <Card>
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <Text className="wrap-anywhere">
                      {Object.hasOwn(labels, entry.action) ? labels[entry.action] : entry.action}
                      {entry.subject ? ` — ${entry.subject}` : ''}
                    </Text>
                    <Text color="subtle"><time dateTime={entry.at}>{formatDateTime(entry.at)}</time></Text>
                  </div>
                  {Object.hasOwn(backupNotices, entry.action) && (
                    <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                      <Text color="subtle">{entry.action.endsWith('_unconfirmed') ? 'Check the vault before trying again.' : 'Encrypted archive saved. Restore not tested.'}</Text>
                      <Link href="#backups">View Backups</Link>
                    </div>
                  )}
                  {(entry.action === 'release_update_available' || entry.action === 'release_check_unavailable') && (
                    <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                      <Text color="subtle">{entry.action === 'release_update_available' ?
                        'A newer stable release was detected. No updates were applied.' : 'Open Overview to check the latest result.'}</Text>
                      <Link href="#overview">View Overview</Link>
                    </div>
                  )}
                </Card>
              </li>
            ))}
          </ol>
          {hasMore && (
            <div>
              <Button type="button" appearance="secondary" disabled={loadingOlder} onClick={() => { void loadOlder() }}>
                {loadingOlder ? 'Loading older activity…' : 'Load older activity'}
              </Button>
            </div>
          )}
        </>
      )}
    </section>
  )
}
