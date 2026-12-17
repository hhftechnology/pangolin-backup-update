import { useState } from 'react'
import { relocateRetentionArchive, type StageArchive } from './stage-archive-api'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Heading, Text } from './yads/components/Text'

const holds: Record<string, string> = {
  'fresh-keeper-rehearsal-required': 'Run a verified rehearsal for a recent backup in this vault before reviewing older copies.',
  'keeper-copy-not-confirmed': 'A backup we need to keep could not be matched to its recorded fingerprint.',
  'candidate-copy-not-confirmed': 'The older copy could not be matched to its recorded fingerprint.',
}

type Plan = { status: 'held'; explanation: string } | { status: 'nothing-to-review' } |
  { status: 'reviewable'; stageId: string; anchor: string; plan: string; digest: string; keep: number }

const stageId = /^[a-z0-9][a-z0-9_-]{0,62}$/
const sha256 = /^[a-f0-9]{64}$/

function object(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

async function review(): Promise<Plan> {
  const response = await fetch('/api/v1/retention-plan', {
    method: 'POST', credentials: 'same-origin', cache: 'no-store',
    headers: { Accept: 'application/json' }, signal: AbortSignal.timeout(10_000),
  })
  const raw: unknown = await response.json().catch(() => null)
  if (!response.ok) throw new Error(object(raw) && typeof raw.error === 'string' && raw.error.length <= 240 ?
    raw.error : 'Could not review retention.')
  if (object(raw)) {
    if (raw.status === 'nothing-to-review') return { status: raw.status }
    if (raw.status === 'held' && typeof raw.reason === 'string' && Object.hasOwn(holds, raw.reason)) {
      return { status: raw.status, explanation: holds[raw.reason] }
    }
    if (raw.status === 'reviewable' && object(raw.candidate) && typeof raw.candidate.stageId === 'string' &&
      stageId.test(raw.candidate.stageId) && typeof raw.candidate.ciphertextSHA256 === 'string' &&
      sha256.test(raw.candidate.ciphertextSHA256) && typeof raw.planSHA256 === 'string' && sha256.test(raw.planSHA256) &&
      typeof raw.anchorStageId === 'string' && stageId.test(raw.anchorStageId) &&
      typeof raw.keep === 'number' && Number.isInteger(raw.keep) && raw.keep >= 1 && raw.keep <= 30) {
      return { status: raw.status, stageId: raw.candidate.stageId, anchor: raw.anchorStageId,
        plan: raw.planSHA256, digest: raw.candidate.ciphertextSHA256, keep: raw.keep }
    }
  }
  throw new Error('The controller returned an invalid retention review.')
}

export function RetentionReview({ disabled, allowQuarantine, onChange }: {
  disabled: boolean; allowQuarantine: boolean; onChange: (next: StageArchive) => void
}) {
  const [busy, setBusy] = useState(false)
  const [plan, setPlan] = useState<Plan>()
  const [problem, setProblem] = useState('')
  const [moved, setMoved] = useState('')
  async function check() {
    if (disabled || busy) return
    setBusy(true)
    setProblem('')
    setPlan(undefined)
    setMoved('')
    try { setPlan(await review()) }
    catch (err) { setProblem(err instanceof Error ? err.message : 'Could not review retention.') }
    finally { setBusy(false) }
  }

  return <section aria-labelledby="retention-review">
    <Card padding={4} className="gap-3 sm:p-6">
      <Heading id="retention-review" level={3} size="lg">Retention review</Heading>
      <Text color="subtle">Check the recent backups you want to keep and review at most one older copy. This check does not move or delete any file.</Text>
      <div><Button type="button" appearance="secondary" disabled={disabled || busy} aria-busy={busy} onClick={() => { void check() }}>
        {busy ? 'Checking vault copies…' : 'Check retention plan'}
      </Button></div>
      {problem && <Banner type="danger" title={problem} />}
      {moved && <Text role="status">{moved}.age moved to quarantine. The file was not deleted.</Text>}
      {plan?.status === 'held' && <Text role="status">{plan.explanation}</Text>}
      {plan?.status === 'nothing-to-review' && <Text role="status">No older unprotected backup in the recent history to review.</Text>}
      {plan?.status === 'reviewable' && <div role="status" className="flex min-w-0 flex-col gap-2">
        <div><Badge>Review only</Badge></div>
        <Text><strong>Older copy:</strong> {plan.stageId}.age</Text>
        <Text><strong>Verified recovery point:</strong> {plan.anchor}.age</Text>
        <Text color="subtle">{plan.keep === 1 ? 'The newest backup’s bytes match.' : `All ${plan.keep} recent backups’ bytes match.`} No files were moved or deleted.</Text>
        <details className="min-w-0">
          <summary className="cursor-pointer">Review fingerprints</summary>
          <Text>Older copy</Text><code className="block wrap-anywhere">{plan.digest}</code>
          <Text>Retention plan</Text><code className="block wrap-anywhere">{plan.plan}</code>
        </details>
        {allowQuarantine && <ArchiveQuarantineAction key={plan.plan} id={plan.stageId} digest={plan.digest}
          plan={plan.plan} disabled={disabled} onChange={next => {
            onChange(next); setMoved(plan.stageId); setPlan(undefined)
          }} />}
      </div>}
    </Card>
  </section>
}


export function ArchiveQuarantineAction({ id, digest, plan, disabled, onChange }: {
  id: string; digest: string; plan?: string; disabled: boolean; onChange: (value: StageArchive) => void
}) {
  const [confirm, setConfirm] = useState(false)
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState('')
  const label = plan ? 'Move to quarantine' : 'Return to vault'
  async function execute() {
    if (!confirm || busy || disabled) return
    setBusy(true)
    setProblem('')
    try {
      onChange(await relocateRetentionArchive(id, digest, plan))
      setConfirm(false)
    } catch (err) {
      setProblem(err instanceof Error ? err.message : 'Could not confirm the archive location. Refresh before retrying.')
      setConfirm(false)
    } finally { setBusy(false) }
  }
  return <div className="flex min-w-0 flex-col items-start gap-2">
    {problem && <Banner type="danger" title={problem} />}
    {confirm && <Text>{plan ?
      <>Move <strong>{id}.age</strong> into the private quarantine. You can return it to the vault later. Nothing will be deleted.</> :
      <>Return <strong>{id}.age</strong> to the active vault without overwriting another file.</>}</Text>}
    <div className="flex flex-wrap gap-2">
      <Button type="button" appearance="secondary" disabled={disabled || busy}
        onClick={() => { if (confirm) { void execute() } else { setProblem(''); setConfirm(true) } }}>
        {busy ? 'Checking and moving…' : confirm ? label : `Review: ${label.toLowerCase()}`}
      </Button>
      {confirm && <Button type="button" appearance="secondary" disabled={busy} onClick={() => setConfirm(false)}>Cancel</Button>}
    </div>
  </div>
}

const quarantineHolds: Record<string, string> = {
  'vault-unavailable': 'The private vault is unavailable.',
  'not-in-quarantine': 'This copy is not confirmed in the current quarantine.',
  'protected-or-in-use': 'This backup is protected or needed by a recovery check.',
  'quarantined-copy-unverified': 'The quarantined file did not match the recorded fingerprint.',
  'relocation-unrecorded': 'This copy has no trusted quarantine timestamp. Keep it or return it to the vault.',
  'quarantine-too-recent': 'Keep this copy in quarantine for at least 24 hours after the recorded move.',
  'fresh-keeper-required': 'A newer retained backup needs a recent verified recovery rehearsal.',
  'keeper-copy-unverified': 'One or more backups that must be kept could not be confirmed.',
}

type QuarantineReviewResult = {
  description: string; bytes?: number; movedAt?: string; keeper?: string;
}

export function QuarantineCloseout({ id, digest, disabled }: { id: string; digest: string; disabled: boolean }) {
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<QuarantineReviewResult>()
  async function check() {
    if (disabled || busy) return
    setBusy(true)
    setResult(undefined)
    try {
      const response = await fetch(`/api/v1/staged-archives/${encodeURIComponent(id)}/quarantine-review`, {
        method: 'POST', credentials: 'same-origin', cache: 'no-store', signal: AbortSignal.timeout(10_000),
        headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
        body: JSON.stringify({ ciphertextSHA256: digest }),
      })
      const data: unknown = response.ok ? await response.json() : null
      if (!object(data) || data.stageId !== id || data.ciphertextSHA256 !== digest || data.canDelete !== false ||
        (data.bytes !== undefined && (typeof data.bytes !== 'number' || !Number.isSafeInteger(data.bytes) ||
          data.bytes < 1 || data.bytes > 72 * 1024 * 1024)) ||
        (data.movedAt !== undefined && (typeof data.movedAt !== 'string' || !Number.isFinite(Date.parse(data.movedAt))))) {
        throw new Error('Could not verify the quarantined backup.')
      }
      if (data.status === 'held' && typeof data.reason === 'string' && Object.hasOwn(quarantineHolds, data.reason)) {
        setResult({ description: quarantineHolds[data.reason], bytes: data.bytes, movedAt: data.movedAt })
      } else if (data.status === 'reviewed' && typeof data.keeperStageId === 'string' && stageId.test(data.keeperStageId) &&
        data.bytes !== undefined && data.movedAt) {
        setResult({ description: 'The quarantined copy and the required keeper files match their recorded fingerprints.',
          bytes: data.bytes, movedAt: data.movedAt, keeper: data.keeperStageId })
      } else throw new Error('Could not verify the quarantined backup.')
    } catch {
      setResult({ description: 'Could not verify the quarantined backup. Refresh and try again.' })
    } finally {
      setBusy(false)
    }
  }
  return <div className="flex min-w-0 flex-col items-start gap-2">
    <Button type="button" appearance="secondary" disabled={disabled || busy}
      aria-label={`Review quarantine for ${id}.age`} onClick={() => { void check() }}>
      {busy ? 'Checking quarantine…' : 'Review quarantined copy'}
    </Button>
    {result && <div role="status" aria-label="Quarantine review result" className="flex min-w-0 flex-col gap-1">
      <Text>{result.description}</Text>
      {result.bytes !== undefined && <Text>{result.bytes.toLocaleString()} verified encrypted bytes in quarantine.</Text>}
      {result.movedAt && <Text>Moved <time dateTime={result.movedAt}>{new Date(result.movedAt).toLocaleString()}</time>.</Text>}
      {result.keeper && <Text>Verified recovery point: {result.keeper}.age</Text>}
      <Text color="subtle">Read-only review. No files were moved or deleted.</Text>
    </div>}
  </div>
}
