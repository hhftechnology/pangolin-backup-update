import { useEffect, useRef, useState } from 'react'
import { ApiError, isRecord, isValidSha256, isValidStageId, requestJson } from './api'
import { ConfirmDialog } from './ConfirmDialog'
import { RecoveryEvidence } from './RecoveryEvidence'
import type { ArchiveHistoryEntry, StageArchive } from './stage-archive-api'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Text } from './yads/components/Text'

const reasonLabels: Record<string, string> = {
  expired_ticket: 'Worker request expired before execution.',
  clock_skew: 'System clock skew detected on the staging ticket.',
  timed_out: 'Staging worker timed out before confirming completion.',
  profile_mismatch: 'Worker enrollment profile does not match controller profile.',
  job_occupied: 'This job ID or destination folder is already occupied on the worker.',
  review_mismatch: 'Approval review digest did not match the worker preview.',
  outcome_missing: 'Worker outcome journal was missing; inspect destination before retrying.',
  ciphertext_mismatch: 'Vault ciphertext did not match the reviewed SHA-256 fingerprint.',
  identity_unavailable: 'Recovery decryption identity is unavailable on the rescue host.',
  execution_failed: 'Rescue copy preparation failed; inspect destination host before retrying.',
  malformed_output: 'Worker produced malformed output.',
}

type StageReview = {
  jobId: string
  backupId: string
  ciphertextSHA256: string
  destinationId: string
  profile: 'with-crowdsec' | 'without-crowdsec'
  reviewSha256: string
}
type Outcome = 'prepared' | 'failed' | 'unconfirmed'
type Job = { review: StageReview; submitted: boolean; serverReason?: string }

function validReview(value: unknown, backupId: string, digest: string, job?: string): value is StageReview {
  return isRecord(value) && value.backupId === backupId && value.ciphertextSHA256 === digest &&
    isValidStageId(value.jobId) && (!job || value.jobId === job) &&
    isValidStageId(value.destinationId) &&
    (value.profile === 'with-crowdsec' || value.profile === 'without-crowdsec') &&
    isValidSha256(value.reviewSha256)
}

async function stageRequest(backupId: string, body: object, deadline: number): Promise<unknown> {
  return requestJson(`/api/v1/staged-archives/${encodeURIComponent(backupId)}/rescue-stage`, {
    method: 'POST',
    body,
    timeoutMs: deadline,
    fallbackError: 'The worker did not confirm the request.',
  })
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
      if (isRecord(value) && typeof value.submitted === 'boolean' && validReview(value.review, backupId, digest)) {
        return { review: value.review, submitted: value.submitted }
      }
    } catch { /* No prior tab-local job can be resumed. */ }
    return undefined
  })
  const [busy, setBusy] = useState(false)
  const inFlight = useRef(false)
  const [outcome, setOutcome] = useState<Outcome>()
  const [error, setError] = useState('')
  const [reasonCode, setReasonCode] = useState('')
  const [abandonOpen, setAbandonOpen] = useState(false)

  // Hydrate server-side durable rescue job state on mount when available (M-14).
  useEffect(() => {
    const controller = new AbortController()
    requestJson(`/api/v1/staged-archives/${encodeURIComponent(backupId)}/rescue-stage`, {
      signal: controller.signal,
      timeoutMs: 6000,
    }).then(raw => {
      if (controller.signal.aborted || !isRecord(raw) || !isRecord(raw.job)) return
      const rec = raw.job
      if (rec.ciphertextSHA256 !== digest || !isValidStageId(rec.jobId) ||
        !isValidStageId(rec.destinationId) || !isValidSha256(rec.reviewSha256)) return
      const state = typeof rec.state === 'string' ? rec.state : ''
      if (state === 'prepared' || state === 'failed' || state === 'unconfirmed') {
        setOutcome(state)
      }
      if (typeof rec.reason === 'string' && rec.reason) setReasonCode(rec.reason)
      setJob(prev => {
        if (prev) return prev
        const restored: StageReview = {
          jobId: rec.jobId as string,
          backupId,
          ciphertextSHA256: digest,
          destinationId: rec.destinationId as string,
          profile: entry.recoveryProfile === 'pabu-isolated-https-gerbil-newt-no-crowdsec-v1' ? 'without-crowdsec' : 'with-crowdsec',
          reviewSha256: rec.reviewSha256 as string,
        }
        return { review: restored, submitted: state !== 'reviewed', serverReason: typeof rec.reason === 'string' ? rec.reason : undefined }
      })
    }, () => undefined)
    return () => controller.abort()
  }, [backupId, digest, entry.recoveryProfile])

  function remember(value: Job) {
    // Record the exact job before submitting approval, so a reconnect
    // always checks status instead of offering the same approval again.
    sessionStorage.setItem(storageKey, JSON.stringify(value))
    setJob(value)
  }

  async function abandonJob() {
    setBusy(true)
    setError('')
    try {
      await requestJson(`/api/v1/staged-archives/${encodeURIComponent(backupId)}/rescue-stage`, {
        method: 'DELETE',
        fallbackError: 'Could not abandon saved rescue job.',
      })
      try { sessionStorage.removeItem(storageKey) } catch { /* ignore */ }
      setJob(undefined)
      setOutcome(undefined)
      setReasonCode('')
      setAbandonOpen(false)
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not abandon saved rescue job.')
    } finally {
      setBusy(false)
    }
  }

  async function act(action: 'preview' | 'approve' | 'status') {
    if (disabled || inFlight.current || (action !== 'preview' && !job) ||
      (action === 'approve' && job?.submitted) || (action === 'preview' && job?.submitted && outcome !== 'failed')) return
    inFlight.current = true
    setBusy(true)
    setError('')
    setReasonCode('')
    try {
      if (action === 'preview') {
        const jobId = crypto.randomUUID()
        const review = await stageRequest(backupId, { action, jobId, ciphertextSHA256: digest }, 68_000)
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
        }, 72_000)
        if (!isRecord(result) || !validReview(result.review, backupId, digest, review.jobId) ||
          result.review.reviewSha256 !== review.reviewSha256 || result.review.destinationId !== review.destinationId ||
          result.review.profile !== review.profile ||
          (result.state !== 'failed' && result.state !== 'prepared' && result.state !== 'unconfirmed')) {
          throw new Error('The worker returned no matching outcome. Check this job before doing anything else.')
        }
        if (typeof result.reason === 'string' && result.reason) setReasonCode(result.reason)
        setOutcome(result.state)
      }
    } catch (err) {
      if (err instanceof ApiError && err.reason) {
        setReasonCode(err.reason)
      }
      setError(err instanceof Error ? err.message : 'The worker did not confirm the request.')
    } finally {
      inFlight.current = false
      setBusy(false)
    }
  }

  const effectiveReason = reasonCode || job?.serverReason || ''
  return <details className="min-w-0 max-w-full">
    <summary className="cursor-pointer">Stage a recovery copy</summary>
    <div className="flex min-w-0 flex-col items-start gap-2">
      <Text color="subtle">Prepare a rescue copy on the enrolled recovery worker. Approval writes a new private copy there; it does not start services or change DNS.</Text>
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
        <div className="flex flex-wrap gap-2">
          {job.submitted ?
            <Button appearance="secondary" disabled={busy || disabled} onClick={() => { void act('status') }}>Check staging status</Button> :
            <Button appearance="secondary" disabled={busy || disabled} onClick={() => { void act('approve') }}>Approve and stage this backup</Button>}
          <Button appearance="secondary" disabled={busy || disabled} onClick={() => setAbandonOpen(true)}>Abandon and review again</Button>
        </div>
      </>}
      {job && outcome === 'prepared' && entry.recoveryEvidenceAvailable &&
        <RecoveryEvidence key={job.review.jobId} entry={entry} disabled={disabled || busy} onVerified={onVerified}
          stage={{ stageJobId: job.review.jobId, stageReviewSha256: job.review.reviewSha256 }} />}
      {job && entry.recoveryVerifiedStageJob === job.review.jobId && entry.recoveryVerifiedStageReview === job.review.reviewSha256 &&
        <Text>Signed isolated service checks verified for this job. Live cutover has not been verified.</Text>}
      {error && <Banner type="danger" title={error}>{effectiveReason ? (reasonLabels[effectiveReason] ?? effectiveReason) : undefined}</Banner>}
      {!error && effectiveReason && <Text color="subtle">{reasonLabels[effectiveReason] ?? effectiveReason}</Text>}
      <div role="status">
        {busy ? <Text>Waiting for the staging worker…</Text> :
          outcome === 'prepared' ? <Text>Recovery copy staged. Staging did not start any services.</Text> :
          outcome === 'failed' ? <Text>Staging failed. Check the recovery workstation before reviewing a new job.</Text> :
          job?.submitted ? <Text>Staging result not yet confirmed. Check this job rather than approving it again.</Text> :
          job ? <Text>Review ready. Nothing has been written.</Text> : null}
      </div>
    </div>
    <ConfirmDialog
      open={abandonOpen}
      title="Abandon saved rescue staging job?"
      description="This clears the saved job tracker on the controller so you can preview a fresh job ID. Any already-written destination folder on the worker remains untouched."
      confirmLabel="Abandon job"
      busy={busy}
      onConfirm={() => { void abandonJob() }}
      onOpenChange={setAbandonOpen}
    />
  </details>
}
