import { useRef, useState } from 'react'
import { readNotificationStatus, triggerNotificationTest } from './api'
import { ConfirmDialog } from './ConfirmDialog'
import { NotificationSetupReview } from './NotificationSetupReview'
import { formatDateTime } from './format'
import { useResource } from './useResource'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Link } from './yads/components/Link'
import { Heading, Text } from './yads/components/Text'

const deliveryLabels = {
  off: 'Off',
  none: 'No deliveries attempted',
  unconfirmed: 'Delivery not confirmed',
  delivered: 'Receiver acknowledged delivery',
} as const

const attemptLabels = {
  pending: 'Queued',
  inflight: 'In progress',
  delivered: 'Acknowledged by receiver',
  failed: 'Delivery not confirmed',
} as const

export function NotificationSettings() {
  const { data, loading, error } = useResource(readNotificationStatus)

  return <Card className="gap-3">
    <Heading level={3} size="base">Notification setup</Heading>
    <div role="status">
      <Badge>{loading ? 'Checking enrollment…' :
        error || !data ? 'Enrollment status unavailable' : data.outcome === 'off' ? 'Not enrolled' : 'Receiver enrolled'}</Badge>
    </div>
    <Text color="subtle">Activating or changing the active receiver still uses deployment configuration. Saved receiver details and signing keys are not shown.</Text>
    <NotificationSetupReview />
    <div><Link href="#activity">Open notification delivery in Activity</Link></div>
  </Card>
}

export function NotificationDelivery({ labelEvent }: { labelEvent: (event: string) => string | undefined }) {
  const { data: delivery, error, loading, refresh } = useResource(readNotificationStatus)
  const [confirmOpen, setConfirmOpen] = useState(false)
  const [testing, setTesting] = useState(false)
  const running = useRef(false)
  const [testMessage, setTestMessage] = useState<{ type: 'success' | 'warning' | 'danger'; text: string }>()

  async function sendTest() {
    if (running.current || !delivery || delivery.outcome === 'off') return
    running.current = true
    setTesting(true)
    setTestMessage(undefined)
    try {
      const outcome = await triggerNotificationTest()
      if (outcome === 'delivered') {
        setTestMessage({ type: 'success', text: 'Receiver acknowledged the test notification.' })
      } else if (outcome === 'unconfirmed') {
        setTestMessage({ type: 'warning', text: 'The controller could not confirm test delivery. Check the receiver before trying again.' })
      } else {
        setTestMessage({ type: 'warning', text: 'No receiver is enrolled. The test was not sent.' })
      }
    } catch (err) {
      setTestMessage({ type: 'danger', text: err instanceof Error ? err.message : 'Could not confirm the test notification.' })
    } finally {
      running.current = false
      setTesting(false)
      setConfirmOpen(false)
      refresh()
    }
  }

  const eventLabel = delivery?.event ? labelEvent(delivery.event) : undefined

  return <Card className="gap-3">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <Heading level={3} id="notification-delivery" size="base">External notifications</Heading>
      <div className="flex flex-wrap items-center gap-2">
        <Button type="button" appearance="secondary" disabled={loading || testing} onClick={refresh}>Refresh delivery status</Button>
        {delivery && !error && delivery.outcome !== 'off' && (
          <Button type="button" appearance="secondary" disabled={loading || testing} onClick={() => {
            setTestMessage(undefined)
            setConfirmOpen(true)
          }}>Send test notification</Button>
        )}
      </div>
    </div>
    {testMessage && <Banner type={testMessage.type} title={testMessage.text} />}
    <div role="status" aria-labelledby="notification-delivery" className="flex flex-col items-start gap-2">
      {loading && <Text color="subtle">Checking delivery status…</Text>}
      {!loading && error && <Text>Could not read notification delivery status.</Text>}
      {!loading && !error && delivery && <>
        <div className="flex flex-wrap items-center gap-2">
          <Badge>{deliveryLabels[delivery.outcome]}</Badge>
          {delivery.pending !== undefined && delivery.pending > 0 && <Badge>{delivery.pending} awaiting delivery</Badge>}
        </div>
        {delivery.outcome === 'off' && <Text color="subtle">Activity stays on this controller.</Text>}
        {delivery.outcome === 'none' && <Text color="subtle">Only new supported events are sent after enrollment.</Text>}
        {eventLabel && delivery.eventAt && <Text color="subtle">
          Latest recorded event with delivery status: {eventLabel}. The event was recorded{' '}
          <time dateTime={delivery.eventAt}>{formatDateTime(delivery.eventAt)}</time>.
        </Text>}
        {delivery.outcome === 'unconfirmed' && <Text color="subtle">
          {delivery.pending && delivery.pending > 0
            ? 'The receiver might not have acknowledged the latest event. The count includes pending and in-progress deliveries.'
            : 'This attempt may not have reached the receiver. It is not retried automatically.'}
        </Text>}
        {delivery.outcome === 'delivered' && <Text color="subtle">Acknowledgment does not confirm downstream delivery or processing.</Text>}
      </>}
    </div>
    {!loading && !error && delivery?.recentAttempts && delivery.outcome !== 'off' && (
      <section aria-labelledby="notification-attempts" className="flex flex-col gap-2">
        <Heading level={4} id="notification-attempts" size="base">Recent deliveries</Heading>
        {delivery.recentAttempts.length ? (
          <ul className="flex flex-col gap-2">
            {delivery.recentAttempts.map(attempt => (
              <li className="flex flex-wrap items-center gap-x-3 gap-y-1" key={attempt.eventId}>
                <Text>{labelEvent(attempt.action) ?? 'Notification event'}</Text>
                <Badge>{attemptLabels[attempt.status]}</Badge>
                <Text color="subtle" size="sm">
                  Recorded <time dateTime={attempt.occurredAt}>{formatDateTime(attempt.occurredAt)}</time>
                  {' · '}{attempt.attempts} {attempt.attempts === 1 ? 'attempt' : 'attempts'}
                  {attempt.nextAttemptAt && <> · Next check <time dateTime={attempt.nextAttemptAt}>{formatDateTime(attempt.nextAttemptAt)}</time></>}
                </Text>
              </li>
            ))}
          </ul>
        ) : <Text color="subtle">No recent delivery records.</Text>}
      </section>
    )}
    <ConfirmDialog
      open={confirmOpen}
      title="Send a test notification?"
      description="This sends one synthetic event to the enrolled receiver. It does not include a backup or change enrollment."
      confirmLabel="Send test"
      busy={testing}
      onOpenChange={setConfirmOpen}
      onConfirm={() => { void sendTest() }}
    />
  </Card>
}
