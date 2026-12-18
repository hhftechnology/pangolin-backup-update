import { AlertTriangle, Download } from 'lucide-react'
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
import { Heading, Text } from './yads/components/Text'

export function IncidentMode() {
  const { data: archives, error, loading, refresh } = useResource(signal => fetchStageArchive('GET', signal))
  const sealed = archives?.history.filter(entry => entry.status === 'sealed' && !entry.quarantined && entry.substatus !== 'retired') ?? []
  const newest = sealed[0]
  const verified = sealed.find(entry => Boolean(entry.recoveryVerifiedAt))

  return (
    <div className="flex max-w-240 flex-col gap-6">
      <Banner type="warning" title="Incident recovery triage (read-only checklist)">
        Use this view during an outage to check backup freshness, export your newest sealed encrypted bundle, and follow offline Quick Rescue without triggering accidental mutations.
      </Banner>

      <RecoveryReadiness />

      <section aria-labelledby="incident-recovery-targets">
        <Card padding={4} className="gap-4 sm:p-6">
          <div className="flex flex-wrap items-start justify-between gap-2">
            <div>
              <Heading id="incident-recovery-targets" level={2} size="lg">Fastest verified recovery targets</Heading>
              <Text color="subtle">Select either the newest sealed archive or the newest isolated-rehearsal-verified archive.</Text>
            </div>
            <Button type="button" appearance="secondary" disabled={loading} onClick={refresh}>Refresh archives</Button>
          </div>

          {error && <Banner type="danger" title="Could not read backup ledger">{error.message}</Banner>}

          {!loading && !newest && (
            <Banner type="danger" title="No unquarantined sealed backups found">
              Inspect Backups for quarantined archives or unconfirmed capture attempts.
            </Banner>
          )}

          {newest && (
            <div className="grid gap-3 sm:grid-cols-2">
              <Card emphasis="subtle" padding={4} className="gap-2">
                <div className="flex items-center justify-between gap-2">
                  <Heading level={3} size="base">Newest sealed archive</Heading>
                  <Badge startIcon={Download}>RPO priority</Badge>
                </div>
                <Text weight="semibold" className="wrap-anywhere">{newest.stageId}.age</Text>
                {newest.finishedAt && <Text color="subtle" size="sm">Sealed {formatDateTime(newest.finishedAt)}</Text>}
                {newest.encryptedExportAvailable && <EncryptedBackupDownload entry={newest} disabled={false} />}
                {newest.offlineRescueAvailable && newest.ciphertextSHA256 && (
                  <OfflineRescue archiveId={newest.stageId} digest={newest.ciphertextSHA256} />
                )}
              </Card>

              <Card emphasis="subtle" padding={4} className="gap-2">
                <div className="flex items-center justify-between gap-2">
                  <Heading level={3} size="base">Newest verified rehearsal</Heading>
                  <Badge startIcon={AlertTriangle}>Proof priority</Badge>
                </div>
                {verified ? (
                  <>
                    <Text weight="semibold" className="wrap-anywhere">{verified.stageId}.age</Text>
                    {verified.recoveryVerifiedAt && <Text color="subtle" size="sm">Verified {formatDateTime(verified.recoveryVerifiedAt)}</Text>}
                    {verified.encryptedExportAvailable && <EncryptedBackupDownload entry={verified} disabled={false} />}
                    {verified.offlineRescueAvailable && verified.ciphertextSHA256 && (
                      <OfflineRescue archiveId={verified.stageId} digest={verified.ciphertextSHA256} />
                    )}
                  </>
                ) : (
                  <Text color="subtle">No recovery-verified backup recorded in active vault.</Text>
                )}
              </Card>
            </div>
          )}

          <div className="flex flex-wrap gap-4">
            <Link href="#backups">Manage backups &amp; quarantine</Link>
            <Link href="#rehearsal">Open DNS move plan</Link>
            <Link href="#hosts">Open Hosts &amp; DNS</Link>
          </div>
        </Card>
      </section>
    </div>
  )
}
