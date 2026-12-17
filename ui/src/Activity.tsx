import { useEffect, useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Link } from './yads/components/Link'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Skeleton } from './yads/components/Skeleton'
import { Heading, Text } from './yads/components/Text'
import { readActivity, type ActivityEntry } from './controller'

const dateTime = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })
const backupNotices: Record<string, string> = {
  backup_sealed: 'Backup sealed',
  backup_unconfirmed: 'Backup not confirmed',
  scheduled_backup_sealed: 'Scheduled backup sealed',
  scheduled_backup_unconfirmed: 'Scheduled backup not confirmed',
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
}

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
}

async function readDelivery(signal: AbortSignal): Promise<Delivery> {
  const response = await fetch('/api/v1/notification-status', {
    signal: AbortSignal.any([signal, AbortSignal.timeout(8000)]), credentials: 'same-origin',
    cache: 'no-store', headers: { Accept: 'application/json' },
  })
  const data: unknown = response.ok ? await response.json() : null
  if (!data || typeof data !== 'object' || Array.isArray(data) || !('outcome' in data) ||
    typeof data.outcome !== 'string' || !Object.hasOwn(deliveryLabels, data.outcome)) {
    throw new Error('Invalid notification status')
  }
  const outcome = data.outcome as keyof typeof deliveryLabels
  if (outcome === 'off' || outcome === 'none') return { outcome }
  if ('event' in data && typeof data.event === 'string' && Object.hasOwn(labels, data.event) && 'eventAt' in data &&
    typeof data.eventAt === 'string' && data.eventAt.length <= 40 && Number.isFinite(Date.parse(data.eventAt))) {
    return { outcome, event: data.event, eventAt: data.eventAt }
  }
  return { outcome }
}

function NotificationDelivery({ generation }: { generation: number }) {
  const [delivery, setDelivery] = useState<Delivery | 'unavailable'>()
  useEffect(() => {
    const controller = new AbortController()
    readDelivery(controller.signal).then(
      next => { if (!controller.signal.aborted) setDelivery(next) },
      () => { if (!controller.signal.aborted) setDelivery('unavailable') },
    )
    return () => controller.abort()
  }, [generation])

  return <Card className="gap-2">
    <Heading level={3} id="notification-delivery" size="base">External notifications</Heading>
    <div role="status" aria-labelledby="notification-delivery" className="flex flex-col items-start gap-2">
      {!delivery ? <Text color="subtle">Checking delivery status…</Text> :
        delivery === 'unavailable' ? <Text>Could not read notification delivery status.</Text> : <>
          <Badge>{deliveryLabels[delivery.outcome]}</Badge>
          {delivery.outcome === 'off' && <Text color="subtle">Activity stays on this controller.</Text>}
          {delivery.outcome === 'none' && <Text color="subtle">Only new supported events are sent after enrollment.</Text>}
          {delivery.event && delivery.eventAt && <Text color="subtle">
            Last attempted event: {labels[delivery.event]}. The event was recorded{' '}
            <time dateTime={delivery.eventAt}>{dateTime.format(new Date(delivery.eventAt))}</time>.
          </Text>}
          {delivery.outcome === 'unconfirmed' && <Text color="subtle">This attempt may not have reached the receiver. It is not retried automatically.</Text>}
          {delivery.outcome === 'delivered' && <Text color="subtle">Acknowledgment does not confirm downstream delivery or processing.</Text>}
        </>}
    </div>
  </Card>
}

export function Activity() {
  const [generation, setGeneration] = useState(0)
  const [state, setState] = useState<{ entries?: ActivityEntry[]; error: boolean; loading: boolean }>({
    error: false, loading: true,
  })
  const { entries, error, loading } = state

  useEffect(() => {
    const controller = new AbortController()
    readActivity(controller.signal).then(
      entries => { if (!controller.signal.aborted) setState({ entries, error: false, loading: false }) },
      () => {
        if (!controller.signal.aborted) {
          setState(previous => ({ ...previous, error: true, loading: false }))
        }
      },
    )
    return () => controller.abort()
  }, [generation])

  function retry() {
    setState(previous => ({ ...previous, loading: true, error: false }))
    setGeneration(value => value + 1)
  }

  return (
    <section className="flex max-w-200 flex-col gap-4" aria-labelledby="activity-heading">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <Heading id="activity-heading" level={2} size="lg">Controller activity</Heading>
          <Text color="subtle">Changes, backup outcomes, and release checks recorded by this controller.</Text>
        </div>
        <Button startIcon={RefreshCw} appearance="secondary" disabled={loading} onClick={retry}>
          {loading ? 'Refreshing…' : error ? 'Retry' : 'Refresh'}
        </Button>
      </div>
      <NotificationDelivery generation={generation} />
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
        <ol className="flex flex-col gap-2">
          {entries.map(entry => (
            <li key={entry.id}>
              <Card>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <Text className="wrap-anywhere">{Object.hasOwn(labels, entry.action) ? labels[entry.action] : entry.action}</Text>
                  <Text color="subtle"><time dateTime={entry.at}>{dateTime.format(new Date(entry.at))}</time></Text>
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
      )}
    </section>
  )
}
