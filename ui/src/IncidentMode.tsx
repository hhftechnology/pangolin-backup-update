import { RefreshCw } from 'lucide-react'
import { RecoveryReadiness } from './RecoveryReadiness'
import { EncryptedBackupDownload } from './EncryptedBackupDownload'
import { OfflineRescue } from './OfflineRescue'
import { fetchStageArchive } from './stage-archive-api'
import { useResource } from './useResource'
import { formatDateTime } from './format'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Link } from './yads/components/Link'
import { Skeleton } from './yads/components/Skeleton'
import { Heading, Text } from './yads/components/Text'

export function IncidentMode({ readOnly = false }: { readOnly?: boolean }) {
  const { data: archives, error, loading, refresh } = useResource(signal => fetchStageArchive('GET', signal))
  const sealed = archives?.history.filter(entry => entry.status === 'sealed' &&
    !entry.quarantined && !entry.quarantineFault && entry.substatus !== 'retired') ?? []
  const newest = sealed[0]
  const verified = sealed.find(entry => Boolean(entry.recoveryVerifiedAt))
  const targets = sealed.filter(entry => entry === newest || entry === verified)

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-col gap-1">
        <Heading level={2} size="xl">Incident recovery triage</Heading>
        <Text color="subtle">Compare available backups and plan offline Quick Rescue. This page never starts a restore or changes DNS.</Text>
      </div>

      <section aria-labelledby="incident-recovery-targets">
        <Card padding={4} className="gap-3 sm:p-6">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Heading id="incident-recovery-targets" level={3} size="lg">Recovery options</Heading>
            <Button type="button" startIcon={RefreshCw} appearance="secondary" disabled={loading} onClick={refresh}>
              {loading ? 'Checking archives…' : error ? 'Retry archives' : 'Refresh archives'}
            </Button>
          </div>

          {loading && !archives && <div role="status">
            <span className="sr-only">Loading backup history</span>
            <Skeleton className="h-20 w-full" />
          </div>}
          {error && <Banner type="danger" title="Could not read backup ledger">
            {error.message} {archives ? 'Showing the last known results. Retry before using an archive.' : 'Retry to check which backups are available.'}
          </Banner>}

          {!loading && !error && archives && !newest && (
            <Banner type="warning" title="No active sealed backups found">
              Inspect Backups for quarantined archives or unconfirmed capture attempts.
            </Banner>
          )}

          {newest && (
            <div className={targets.length > 1 ? 'grid gap-3 lg:grid-cols-2' : undefined}>
              {targets.map(entry => <Card key={entry.stageId} emphasis="subtle" padding={4}>
                <div className="flex flex-wrap items-center gap-2">
                  <Heading level={4} size="base">{entry === newest ? 'Newest sealed archive' : 'Newest verified rehearsal'}</Heading>
                  {entry.recoveryVerifiedAt ? <Badge color="green">Rehearsal verified</Badge> : <Badge color="amber">No rehearsal recorded</Badge>}
                </div>
                <Text weight="semibold" className="font-mono wrap-anywhere">{entry.stageId}.age</Text>
                {entry.finishedAt && <Text color="subtle" size="sm">Sealed {formatDateTime(entry.finishedAt)}</Text>}
                {entry.recoveryVerifiedAt && <Text color="subtle" size="sm">Rehearsal verified {formatDateTime(entry.recoveryVerifiedAt)}. Recheck the stored copy before recovery.</Text>}
                {entry.encryptedExportAvailable && <EncryptedBackupDownload entry={entry} disabled={readOnly || loading || Boolean(error)} />}
                {entry.offlineRescueAvailable && entry.ciphertextSHA256 && (
                  <OfflineRescue archiveId={entry.stageId} digest={entry.ciphertextSHA256} />
                )}
              </Card>)}
            </div>
          )}
          {newest && !verified && <Text color="subtle">No active archive has a verified recovery rehearsal. Sealing alone does not prove that a backup can be restored.</Text>}

          <div className="flex flex-wrap gap-x-4 gap-y-2">
            <Link href="#backups">Manage backups &amp; quarantine</Link>
            <Link href="#rehearsal">Open DNS move plan</Link>
            <Link href="#hosts">Open Hosts &amp; DNS</Link>
          </div>
        </Card>
      </section>
      <RecoveryReadiness />
    </div>
  )
}
