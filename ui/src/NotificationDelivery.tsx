import { useRef, useState } from 'react'
import { readNotificationStatus, triggerNotificationTest } from './api'
import { TaskLinks } from './TaskLinks'
import { ConfirmDialog } from './ConfirmDialog'
import { saveManaged, useManaged } from './managed'
import { NotificationSetupReview, useReceiverSetup } from './NotificationSetupReview'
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
  const status = useResource(readNotificationStatus)
  const { data, loading, error } = status
  const setup = useReceiverSetup()
  const managed = useManaged()
  const active = managed.data?.notifications
  const draft = setup.data?.savedDraft
  const [action, setAction] = useState<'activate' | 'disable'>()
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState(false)
  const changing = useRef(false)

  async function applyReceiver() {
    if (!managed.data || !action || changing.current) return
    changing.current = true
    setBusy(true)
    setProblem(false)
    try {
      const draftRevision = action === 'activate' ? draft?.revision : 0
      const result = await saveManaged('notifications', { revision: managed.data.revision, action, draftRevision })
      if (result.notifications.enabled !== (action === 'activate') || result.notifications.activeRevision !== draftRevision) {
        setProblem(true)
      }
      if (setup.data?.mode === 'environment') setup.refresh()
    } catch {
      setProblem(true)
      setup.refresh()
    } finally {
      changing.current = false
      setBusy(false)
      setAction(undefined)
      managed.refresh()
      status.refresh()
    }
  }

  return <div className="flex flex-col gap-4">
    <Heading level={2} size="xl">Notification setup</Heading>
    <TaskLinks label="Notification steps" tasks={[
      { label: 'Receiver', target: 'receiver-step' },
      { label: 'Activation', target: 'activation-step' },
      { label: 'Test & history', target: 'test-step' },
    ]} />
    <Card padding={4} className="gap-3 sm:p-6">
    <Heading id="receiver-step" tabIndex={-1} level={3} size="lg">1. Review the receiver</Heading>
    <div role="status">
      <Badge>{loading ? 'Checking enrollment…' :
        error || !data ? 'Enrollment status unavailable' : data.outcome === 'off' ? 'Not enrolled' : 'Receiver enrolled'}</Badge>
    </div>
    <Text color="subtle">Saving a draft leaves the current delivery settings in place. Saved receiver details and signing keys are not shown.</Text>
    <NotificationSetupReview setup={setup} activeRevision={active?.activeRevision} />
    </Card>
    <Card padding={4} className="gap-3 sm:p-6">
      <Heading id="activation-step" tabIndex={-1} level={3} size="lg">2. Activate or change delivery</Heading>
      {managed.loading ? <Text role="status">Checking delivery settings...</Text> :
        managed.error || !active ? <div className="flex flex-wrap items-center gap-2">
          <Text color="subtle">Delivery controls are unavailable.</Text>
          <Button type="button" appearance="secondary" onClick={managed.refresh}>Retry delivery controls</Button>
        </div> : <>
          <Text>{active.enabled ? active.activeRevision > 0
            ? `Delivery is enabled for revision ${active.activeRevision}.`
            : 'Delivery uses the deployment receiver.' : 'Delivery is disabled.'}</Text>
          <div className="flex flex-wrap gap-2">
            {draft && draft.revision !== active.activeRevision && setup.data?.mode === 'off' && !setup.error && !setup.loading
              ? <Button type="button" disabled={busy} onClick={() => setAction('activate')}>Activate revision {draft.revision}</Button>
              : !draft && <Text color="subtle">Save a receiver draft above to enable a new destination.</Text>}
            {active.enabled && <Button type="button" appearance="secondary" disabled={busy} onClick={() => setAction('disable')}>Disable delivery</Button>}
          </div>
        </>}
      {problem && <Banner type="danger" title="Could not confirm the change">Check the refreshed receiver and delivery status before trying again.</Banner>}
      <ConfirmDialog open={Boolean(action)} busy={busy} destructive={action === 'disable'}
        title={action === 'activate' ? `Activate receiver revision ${draft?.revision}?` : 'Disable notification delivery?'}
        description={action === 'activate'
          ? 'New events will go to this receiver. Changing destinations clears queued notifications for the previous receiver. No test will be sent.'
          : 'This stops delivery and clears queued notifications. The saved draft remains available. Delivery will stay off after restart.'}
        confirmLabel={action === 'activate' ? 'Activate receiver' : 'Disable delivery'}
        onOpenChange={open => { if (!open) setAction(undefined) }} onConfirm={() => { void applyReceiver() }} />
    </Card>
    <Heading id="test-step" tabIndex={-1} level={3} size="lg">3. Test and verify delivery</Heading>
    <DeliveryPanel key={active?.enabled ? active.activeRevision : 'off'} status={status} labelEvent={event => event === 'notification_test' ? 'Test notification' : undefined} />
    <Link href="#activity">Open notification delivery in Activity</Link>
  </div>
}

type DeliveryProps = { labelEvent: (event: string) => string | undefined }

export function NotificationDelivery(props: DeliveryProps) {
  const status = useResource(readNotificationStatus)
  return <DeliveryPanel {...props} status={status} />
}

function DeliveryPanel({ labelEvent, status }: DeliveryProps & {
  status: ReturnType<typeof useResource<Awaited<ReturnType<typeof readNotificationStatus>>>>
}) {
  const { data: delivery, error, loading, refresh } = status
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

  return <Card padding={4} className="gap-3 sm:p-6">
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
    {testMessage && <>
      <Heading level={4} size="base">Latest test result</Heading>
      <Banner type={testMessage.type} title={testMessage.text} />
      <Heading level={4} size="base">Recorded event delivery</Heading>
    </>}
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
