import { Archive, CalendarClock, HardDrive, RefreshCw, Server, ShieldAlert, ShieldCheck, Webhook, Wrench } from 'lucide-react'
import { readHealth, type HealthSummary } from './api'
import { formatAgeHours, formatDateTimeInZone } from './format'
import { useResource } from './useResource'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Icon } from './yads/components/Icon'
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
  const readiness = useResource(readHealth)
  return <ReadinessSummary {...readiness} />
}

export function ReadinessSummary({ data: health, error, loading, refresh }: {
  data?: HealthSummary; error?: Error; loading: boolean; refresh: () => void
}) {

  return (
    <section className="flex flex-col gap-3" aria-labelledby="recovery-readiness-heading">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <Heading id="recovery-readiness-heading" level={2} size="lg">Recovery readiness</Heading>
        </div>
        <Button type="button" startIcon={RefreshCw} appearance="secondary" disabled={loading} onClick={refresh}
          aria-label={error ? 'Retry readiness' : 'Refresh readiness'}>
          <span className="hidden sm:inline">{loading ? 'Checking…' : error ? 'Retry readiness' : 'Refresh readiness'}</span>
        </Button>
      </div>

      {error && (
        <Banner type="danger" title="Couldn’t check recovery readiness">
          {health ? 'Showing last known values. Retry to check current status.' : 'Check the controller connection and retry.'}
        </Banner>
      )}

      {loading && !health && (
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3" aria-hidden="true">
          {[1, 2, 3, 4, 5, 6].map(k => <Card key={k}><Skeleton className="h-4 w-28" /><Skeleton className="h-5 w-40" /></Card>)}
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
          <dl className="grid gap-2 sm:grid-cols-2 sm:gap-3 lg:grid-cols-3">
            <Card className="min-w-0 flex-row flex-wrap items-center justify-between gap-2 sm:flex-col sm:items-start sm:justify-start">
              <dt className="flex items-center gap-2 text-content-subtle"><Icon icon={Archive} />Recent sealed backup</dt>
              <dd className="flex min-w-0 max-w-full flex-col items-start gap-1 wrap-anywhere">
                {health.newestSealed ? (
                  <>
                    <Text weight="semibold" className="wrap-anywhere">{health.newestSealed.id}.age</Text>
                    <Badge className="max-w-full whitespace-normal" color={health.backupStale ? 'amber' : 'blue'}>{health.newestSealed.ageHours !== undefined ? formatAgeHours(health.newestSealed.ageHours) : 'Sealed'}</Badge>
                  </>
                ) : (
                  <Badge className="max-w-full whitespace-normal">No recent copy located</Badge>
                )}
              </dd>
            </Card>

            <Card className="min-w-0 flex-row flex-wrap items-center justify-between gap-2 sm:flex-col sm:items-start sm:justify-start">
              <dt className="flex items-center gap-2 text-content-subtle"><Icon icon={ShieldCheck} />Signed rehearsal</dt>
              <dd className="flex min-w-0 max-w-full flex-col items-start gap-1 wrap-anywhere">
                {health.newestVerified ? (
                  <>
                    <Text weight="semibold" className="wrap-anywhere">{health.newestVerified.id}.age</Text>
                    <Badge className="max-w-full whitespace-normal" color="emerald">Recorded {health.newestVerified.ageHours !== undefined ? formatAgeHours(health.newestVerified.ageHours) : ''}</Badge>
                  </>
                ) : (
                  <Badge className="max-w-full whitespace-normal">No signed record with a located copy</Badge>
                )}
              </dd>
            </Card>

            <Card className="min-w-0 flex-row flex-wrap items-center justify-between gap-2 sm:flex-col sm:items-start sm:justify-start">
              <dt className="flex items-center gap-2 text-content-subtle"><Icon icon={CalendarClock} />Schedule</dt>
              <dd className="flex min-w-0 max-w-full flex-col items-start gap-1 wrap-anywhere">
                {!health.scheduleEnabled ? (
                  <Badge className="max-w-full whitespace-normal">Off</Badge>
                ) : health.schedulePaused ? (
                  <Badge className="max-w-full whitespace-normal">Paused</Badge>
                ) : (
                  <>
                    <Badge className="max-w-full whitespace-normal" color="blue">Active ({health.scheduleTimezone ?? 'UTC'})</Badge>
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

            <Card className="min-w-0 flex-row flex-wrap items-center justify-between gap-2 sm:flex-col sm:items-start sm:justify-start">
              <dt className="flex items-center gap-2 text-content-subtle"><Icon icon={HardDrive} />Vault storage</dt>
              <dd className="flex min-w-0 max-w-full flex-col items-start gap-1 wrap-anywhere">
                <Badge className="max-w-full whitespace-normal" color={health.vaultReachable ? 'emerald' : health.vaultConfigured ? 'amber' : 'neutral'}>{!health.vaultConfigured ? 'Not configured' : health.vaultReachable ? 'Private directory reachable' : 'Unavailable or non-private'}</Badge>
                {health.readOnly && <Badge startIcon={ShieldAlert}>Read-only mode</Badge>}
              </dd>
            </Card>

            <Card className="min-w-0 flex-row flex-wrap items-center justify-between gap-2 sm:flex-col sm:items-start sm:justify-start">
              <dt className="flex items-center gap-2 text-content-subtle"><Icon icon={Server} />Staging worker</dt>
              <dd className="flex min-w-0 max-w-full flex-col items-start gap-1 wrap-anywhere">
                <Badge className="max-w-full whitespace-normal" color={!health.rescueWorker.enrolled ? 'neutral' : health.rescueWorker.healthy ? 'emerald' : 'amber'}>{!health.rescueWorker.enrolled ? 'Not enrolled' : health.rescueWorker.healthy ? 'Heartbeat matches enrollment' : 'Heartbeat stale, missing or mismatched'}</Badge>
                {health.rescueWorker.profile && <Text color="subtle" size="sm">Profile: {health.rescueWorker.profile}</Text>}
              </dd>
            </Card>

            <Card className="min-w-0 flex-row flex-wrap items-center justify-between gap-2 sm:flex-col sm:items-start sm:justify-start">
              <dt className="flex items-center gap-2 text-content-subtle"><Icon icon={Wrench} />VPS prerequisites</dt>
              <dd className="flex min-w-0 max-w-full flex-col items-start gap-1 wrap-anywhere">
                {!health.hostChecks.length ? <>
                  <Badge className="max-w-full whitespace-normal">Not checked yet</Badge>
                  <Link href="#hosts/vps">Check a VPS</Link>
                </> : <ul className="flex flex-col gap-1">
                  {health.hostChecks.map(check => <li key={check.hostId} className="flex flex-wrap items-center gap-2">
                    <Text size="sm" weight="semibold">{check.hostName}</Text>
                    <Badge className="max-w-full whitespace-normal" color={check.missing ? 'amber' : check.current ? 'emerald' : 'neutral'}>
                      {check.missing ? check.missing + ' missing' : check.current ? 'Ready' : 'Check again'}
                    </Badge>
                  </li>)}
                  {health.hostChecks.some(check => check.missing > 0) && <li><Link href="#hosts/vps">See install commands</Link></li>}
                </ul>}
              </dd>
            </Card>

            <Card className="min-w-0 flex-row flex-wrap items-center justify-between gap-2 sm:flex-col sm:items-start sm:justify-start">
              <dt className="flex items-center gap-2 text-content-subtle"><Icon icon={Webhook} />External webhooks</dt>
              <dd className="flex min-w-0 max-w-full flex-col items-start gap-1 wrap-anywhere">
                <Badge className="max-w-full whitespace-normal" color={health.notifications.outcome === 'unconfirmed' ? 'amber' : 'neutral'}>{health.notifications.outcome === 'off' ? 'Off' : health.notifications.outcome === 'none' ? 'Ready' : health.notifications.outcome === 'delivered' ? 'Delivered' : 'Delivery unconfirmed'}</Badge>
                {health.notifications.pending ? <Text color="subtle" size="sm">{health.notifications.pending} pending delivery retry</Text> : null}
              </dd>
            </Card>
          </dl>
          <div className="flex flex-wrap gap-4">
            <Link href="#backups">Open Backups</Link>
            <Link href="#incident">Open Incident triage</Link>
            <Link href="#updates">Check for updates</Link>
            <Link href="#settings/notifications">Manage notifications</Link>
          </div>
        </>
      )}
    </section>
  )
}
