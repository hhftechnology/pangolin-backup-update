import { useEffect, useRef, useState } from 'react'
import { attachRehearsalRecovery, InventoryError, readRehearsal, type RehearsalDraft, type RehearsalRecoveryReference } from './hosts-dns-api'
import { crowdSecRecoveryProfile, fetchStageArchive } from './stage-archive-api'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Link } from './yads/components/Link'
import { Heading, Text } from './yads/components/Text'

export function RehearsalRecovery({ draft, onAttached }: { draft: RehearsalDraft; onAttached: (draft: RehearsalDraft) => void }) {
  const request = useRef<AbortController | null>(null)
  const [busy, setBusy] = useState(false)
  const [candidate, setCandidate] = useState<RehearsalRecoveryReference>()
  const [notice, setNotice] = useState('')
  useEffect(() => () => request.current?.abort(), [])

  async function act() {
    if (request.current) return
    const controller = new AbortController()
    request.current = controller
    setBusy(true)
    setNotice('')
    try {
      if (candidate) {
        await attachRehearsalRecovery(draft.revision, candidate, controller.signal)
        const saved = await readRehearsal(controller.signal)
        if (saved?.revision !== draft.revision || !saved.recoveryReference ||
            saved.recoveryReference.stageJobId !== candidate.stageJobId || saved.recoveryReference.backupId !== candidate.backupId ||
            saved.recoveryReference.stageReviewSha256 !== candidate.stageReviewSha256 ||
            saved.recoveryReference.ciphertextSha256 !== candidate.ciphertextSha256 || saved.recoveryReference.completedAt !== candidate.completedAt) {
          throw new Error('The saved draft changed. Reload it to see its current reference.')
        }
        if (!controller.signal.aborted) onAttached(saved)
      } else {
        const archive = await fetchStageArchive('GET', controller.signal)
        const now = Date.now()
        const current = archive.history.find(entry => entry.status === 'sealed' && !entry.quarantined && entry.recoveryVerifiedStageJob &&
          entry.recoveryVerifiedStageReview && entry.recoveryVerifiedAt && now - Date.parse(entry.recoveryVerifiedAt) >= 0 &&
          now - Date.parse(entry.recoveryVerifiedAt) < 2 * 60 * 60 * 1000)
        if (controller.signal.aborted) return
        if (current?.ciphertextSHA256 && current.recoveryVerifiedStageJob && current.recoveryVerifiedStageReview &&
            current.recoveryVerifiedAt && current.recoveryProfile) {
          setCandidate({ backupId: current.stageId, ciphertextSha256: current.ciphertextSHA256,
            stageJobId: current.recoveryVerifiedStageJob, stageReviewSha256: current.recoveryVerifiedStageReview,
            profile: current.recoveryProfile, completedAt: Math.floor(Date.parse(current.recoveryVerifiedAt) / 1000) })
        } else {
          setNotice('No recently verified staging job is available. Finish a signed Quick Rescue check in Backups.')
        }
      }
    } catch (err) {
      if (!controller.signal.aborted) {
        setCandidate(undefined)
        setNotice(err instanceof InventoryError ? err.message : 'Could not confirm the recovery reference. Reload the draft before trying again.')
      }
    } finally {
      if (!controller.signal.aborted) setBusy(false)
      request.current = null
    }
  }

  const displayed = draft.recoveryReference ?? candidate
  return <Card padding={4} className="gap-3 sm:p-6">
    <Heading level={3} size="lg">Isolated recovery reference</Heading>
    <Text color="subtle">Attach the signed result for the exact backup and staging job to this draft. This records an isolated rehearsal only. It does not prove where the backup came from or that either selected VPS is ready.</Text>
    {displayed && <div aria-live="polite" className="flex min-w-0 flex-col gap-1">
      <Text weight="semibold" className="wrap-anywhere">{displayed.backupId} · {displayed.profile === crowdSecRecoveryProfile ? 'With CrowdSec' : 'Without CrowdSec'}</Text>
      <Text className="wrap-anywhere">Staging job: {displayed.stageJobId}</Text>
      <Text className="wrap-anywhere">Encrypted backup: {displayed.ciphertextSha256}</Text>
      <Text color="subtle">Verified {new Date(displayed.completedAt * 1000).toLocaleString()}</Text>
    </div>}
    {draft.recoveryReference
      ? <Text color="subtle">Saved with this revision as a historical reference. Save a new draft revision to select a different backup.</Text>
      : <div className="flex flex-wrap gap-3">
          <Button type="button" appearance="secondary" disabled={busy} onClick={() => { void act() }}>
            {busy ? 'Checking…' : candidate ? 'Attach this recovery reference' : 'Find a signed staging job'}
          </Button>
          <Link href="#backups">Open Backups</Link>
        </div>}
    {notice && <Banner type="warning" title={notice} />}
  </Card>
}
