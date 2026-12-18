import { useRef, useState } from 'react'
import { RecoveryEvidence } from './RecoveryEvidence'
import type { ArchiveHistoryEntry, StageArchive } from './stage-archive-api'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Text } from './yads/components/Text'

const idPattern = /^[a-z0-9][a-z0-9_-]{0,62}$/
const digestPattern = /^[0-9a-f]{64}$/

type StageReview = {
  jobId: string
  backupId: string
  ciphertextSHA256: string
  destinationId: string
  profile: 'with-crowdsec' | 'without-crowdsec'
  reviewSha256: string
}
type Outcome = 'prepared' | 'failed' | 'unconfirmed'
type Job = { review: StageReview; submitted: boolean }

function record(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}
function validReview(value: unknown, backupId: string, digest: string, job?: string): value is StageReview {
  return record(value) && value.backupId === backupId && value.ciphertextSHA256 === digest &&
    typeof value.jobId === 'string' && idPattern.test(value.jobId) && (!job || value.jobId === job) &&
    typeof value.destinationId === 'string' && idPattern.test(value.destinationId) &&
    (value.profile === 'with-crowdsec' || value.profile === 'without-crowdsec') &&
    typeof value.reviewSha256 === 'string' && digestPattern.test(value.reviewSha256)
}

async function stageRequest(backupId: string, body: object, deadline: number): Promise<unknown> {
  const response = await fetch(`/api/v1/staged-archives/${encodeURIComponent(backupId)}/rescue-stage`, {
    method: 'POST', credentials: 'same-origin', cache: 'no-store',
    headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
    body: JSON.stringify(body), signal: AbortSignal.timeout(deadline),
  })
  const value: unknown = await response.json().catch(() => null)
  if (!response.ok) throw new Error(record(value) && typeof value.error === 'string' && value.error.length < 240 ?
    value.error : 'The worker did not confirm the request.')
  return value
}

export function RescueStage({ entry, digest, disabled, onVerified }: {
  entry: ArchiveHistoryEntry; digest: string; disabled: boolean; onVerified: (next: StageArchive) => void
}) {
  const backupId = entry.stageId
  const storageKey = `pabu-rescue-stage:${backupId}:${digest}`
  const [job, setJob] = useState<Job | undefined>(() => {
    try {
      const raw = sessionStorage.getItem(storageKey)
      const value: unknown = raw && raw.length <= 2048 ? JSON.parse(raw) : null
      if (record(value) && typeof value.submitted === 'boolean' && validReview(value.review, backupId, digest)) {
        return { review: value.review, submitted: value.submitted }
      }
    } catch { /* No prior tab-local job can be resumed. */ }
    return undefined
  })
  const [busy, setBusy] = useState(false)
  const inFlight = useRef(false)
  const [outcome, setOutcome] = useState<Outcome>()
  const [error, setError] = useState('')

  function remember(value: Job) {
    // Record the exact job before submitting approval, so a reconnect
    // always checks status instead of offering the same approval again.
    sessionStorage.setItem(storageKey, JSON.stringify(value))
    setJob(value)
  }

  async function act(action: 'preview' | 'approve' | 'status') {
    if (disabled || inFlight.current || (action !== 'preview' && !job) ||
      (action === 'approve' && job?.submitted) || (action === 'preview' && job?.submitted && outcome !== 'failed')) return
    inFlight.current = true
    setBusy(true)
    setError('')
    try {
      if (action === 'preview') {
        const jobId = crypto.randomUUID()
        const review = await stageRequest(backupId, { action, jobId, ciphertextSHA256: digest }, 65_000)
        if (!validReview(review, backupId, digest, jobId)) throw new Error('The destination review did not match this backup.')
        remember({ review, submitted: false })
        setOutcome(undefined)
      } else if (job) {
        const { review } = job
        if (action === 'approve') {
          try { remember({ review, submitted: true }) } catch {
            throw new Error('Allow session storage before staging so this tab can recover the job after reconnecting.')
          }
        }
        const result = await stageRequest(backupId, {
          action, jobId: review.jobId, ciphertextSHA256: digest, reviewSha256: review.reviewSha256,
        }, action === 'approve' ? 73_000 : 12_000)
        if (!record(result) || !validReview(result.review, backupId, digest, review.jobId) ||
          result.review.reviewSha256 !== review.reviewSha256 || result.review.destinationId !== review.destinationId ||
          result.review.profile !== review.profile ||
          (result.state !== 'failed' && result.state !== 'prepared' && result.state !== 'unconfirmed')) {
          throw new Error('The worker returned no matching outcome. Check this job before doing anything else.')
        }
        setOutcome(result.state)
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'The worker did not confirm the request.')
    } finally {
      inFlight.current = false
      setBusy(false)
    }
  }

  return <details className="min-w-0 max-w-full">
    <summary className="cursor-pointer">Stage a recovery copy</summary>
    <div className="flex min-w-0 flex-col items-start gap-2">
      <Text color="subtle">Review this backup on the enrolled worker. Approval writes a new private copy there; it does not start services or change DNS.</Text>
      {(!job || outcome === 'failed') && <Button appearance="secondary" disabled={busy || disabled} onClick={() => { void act('preview') }}>
        Review recovery staging
      </Button>}
      {job && <>
        <Text><strong>Destination:</strong> {job.review.destinationId}</Text>
        <Text><strong>Planned profile:</strong> {job.review.profile === 'with-crowdsec' ? 'with CrowdSec' : 'without CrowdSec'}</Text>
        <Text className="wrap-anywhere"><strong>Job:</strong> {job.review.jobId}</Text>
        <details className="min-w-0 max-w-full">
          <summary className="cursor-pointer">Review fingerprint</summary>
          <Text className="wrap-anywhere">{job.review.reviewSha256}</Text>
        </details>
        {job.submitted ?
          <Button appearance="secondary" disabled={busy || disabled} onClick={() => { void act('status') }}>Check staging status</Button> :
          <Button appearance="secondary" disabled={busy || disabled} onClick={() => { void act('approve') }}>Approve and stage this backup</Button>}
      </>}
      {job && outcome === 'prepared' && entry.recoveryEvidenceAvailable &&
        <RecoveryEvidence key={job.review.jobId} entry={entry} disabled={disabled || busy} onVerified={onVerified}
          stage={{ stageJobId: job.review.jobId, stageReviewSha256: job.review.reviewSha256 }} />}
      {job && entry.recoveryVerifiedStageJob === job.review.jobId && entry.recoveryVerifiedStageReview === job.review.reviewSha256 &&
        <Text>Signed isolated service checks verified for this job. Live cutover has not been verified.</Text>}
      {error && <Banner type="danger" title={error} />}
      <div role="status">
        {busy ? <Text>Waiting for the staging worker…</Text> :
          outcome === 'prepared' ? <Text>Recovery copy staged. Staging did not start any services.</Text> :
          outcome === 'failed' ? <Text>Staging failed. Check the recovery workstation before reviewing a new job.</Text> :
          job?.submitted ? <Text>Staging result not yet confirmed. Check this job rather than approving it again.</Text> :
          job ? <Text>Review ready. Nothing has been written.</Text> : null}
      </div>
    </div>
  </details>
}
