import { RefreshCw, ShieldAlert } from 'lucide-react'
import { readHealth } from './api'
import { formatAgeHours, formatDateTimeInZone } from './format'
import { useResource } from './useResource'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Link } from './yads/components/Link'
import { Skeleton } from './yads/components/Skeleton'
import { Heading, Text } from './yads/components/Text'

const skipLabels: Record<string, string> = {
  paused: 'Schedule paused by operator',
  before_cutoff: 'Waiting for next scheduled slot after resume or cadence change',
  stale_revision: 'Schedule revision updated concurrently',
  already_recorded: 'Scheduled slot already recorded',
  retry_exhausted: 'Scheduled retry limit reached',
}

export function RecoveryReadiness() {
  const { data: health, error, loading, refresh } = useResource(readHealth)

  return (
    <section className="flex max-w-240 flex-col gap-3" aria-labelledby="recovery-readiness-heading">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <Heading id="recovery-readiness-heading" level={2} size="lg">Recovery readiness</Heading>
          <Text color="subtle">Recent backup and rehearsal records, plus current controller checks. This does not reverify backups, test writes, or prove that recovered services can start.</Text>
        </div>
        <Button type="button" startIcon={RefreshCw} appearance="secondary" disabled={loading} onClick={refresh}>
          {loading ? 'Checking…' : error ? 'Retry readiness' : 'Refresh readiness'}
        </Button>
      </div>

      {error && (
        <Banner type="danger" title="Couldn’t check recovery readiness">
          Check the controller connection and retry.
        </Banner>
      )}

      {loading && !health && (
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3" aria-hidden="true">
          {[1, 2, 3].map(k => <Card key={k}><Skeleton className="h-4 w-28" /><Skeleton className="h-5 w-40" /></Card>)}
        </div>
      )}

      {health && (
        <>
          {health.backupStale && (
            <Banner type="warning" title="Scheduled backups exceed freshness threshold">
              {health.freshnessHours
                ? `No sealed scheduled backup recorded within the last ${health.freshnessHours} hours.`
                : 'Newest sealed scheduled backup is overdue.'}
            </Banner>
          )}
          <dl className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
            <Card>
              <dt className="text-content-subtle">Recent sealed backup record</dt>
              <dd className="flex flex-col items-start gap-1">
                {health.newestSealed ? (
                  <>
                    <Text weight="semibold" className="wrap-anywhere">{health.newestSealed.id}.age</Text>
                    <Badge>{health.newestSealed.ageHours !== undefined ? formatAgeHours(health.newestSealed.ageHours) : 'Sealed'}</Badge>
                  </>
                ) : (
                  <Badge>No recent copy located</Badge>
                )}
              </dd>
            </Card>

            <Card>
              <dt className="text-content-subtle">Latest signed rehearsal record</dt>
              <dd className="flex flex-col items-start gap-1">
                {health.newestVerified ? (
                  <>
                    <Text weight="semibold" className="wrap-anywhere">{health.newestVerified.id}.age</Text>
                    <Badge>Recorded {health.newestVerified.ageHours !== undefined ? formatAgeHours(health.newestVerified.ageHours) : ''}</Badge>
                  </>
                ) : (
                  <Badge>No signed record with a located copy</Badge>
                )}
              </dd>
            </Card>

            <Card>
              <dt className="text-content-subtle">Schedule</dt>
              <dd className="flex flex-col items-start gap-1">
                {!health.scheduleEnabled ? (
                  <Badge>Off</Badge>
                ) : health.schedulePaused ? (
                  <Badge>Paused</Badge>
                ) : (
                  <>
                    <Badge>Active ({health.scheduleTimezone ?? 'UTC'})</Badge>
                    {health.nextScheduledUtc && (
                      <Text color="subtle" size="sm">
                        Next: <time dateTime={health.nextScheduledUtc}>{formatDateTimeInZone(health.nextScheduledUtc, health.scheduleTimezone)}</time>
                      </Text>
                    )}
                    {health.lastSkipReason && (
                      <Text color="subtle" size="sm">Last skip: {skipLabels[health.lastSkipReason] ?? health.lastSkipReason}</Text>
                    )}
                  </>
                )}
              </dd>
            </Card>

            <Card>
              <dt className="text-content-subtle">Vault storage</dt>
              <dd className="flex flex-col items-start gap-1">
                <Badge>{!health.vaultConfigured ? 'Not configured' : health.vaultReachable ? 'Private directory reachable' : 'Unavailable or non-private'}</Badge>
                {health.readOnly && <Badge startIcon={ShieldAlert}>Read-only mode</Badge>}
              </dd>
            </Card>

            <Card>
              <dt className="text-content-subtle">Rescue staging worker</dt>
              <dd className="flex flex-col items-start gap-1">
                <Badge>{!health.rescueWorker.enrolled ? 'Not enrolled' : health.rescueWorker.healthy ? 'Heartbeat matches enrollment' : 'Heartbeat stale, missing or mismatched'}</Badge>
                {health.rescueWorker.profile && <Text color="subtle" size="sm">Profile: {health.rescueWorker.profile}</Text>}
              </dd>
            </Card>

            <Card>
              <dt className="text-content-subtle">External webhooks</dt>
              <dd className="flex flex-col items-start gap-1">
                <Badge>{health.notifications.outcome === 'off' ? 'Off' : health.notifications.outcome === 'none' ? 'Ready' : health.notifications.outcome === 'delivered' ? 'Delivered' : 'Delivery unconfirmed'}</Badge>
                {health.notifications.pending ? <Text color="subtle" size="sm">{health.notifications.pending} pending delivery retry</Text> : null}
              </dd>
            </Card>
          </dl>
          <div className="flex flex-wrap gap-4">
            <Link href="#backups">Open Backups</Link>
            <Link href="#incident">Open Incident triage</Link>
          </div>
        </>
      )}
    </section>
  )
}
