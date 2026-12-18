import { useState } from 'react'
import { ConfirmDialog } from './ConfirmDialog'
import { formatDateTime } from './format'
import { isRecord, isValidSha256, isValidStageId, requestJson } from './api'
import {
  deleteQuarantinedArchive, relocateRetentionArchive, retireMissingArchive, type StageArchive,
} from './stage-archive-api'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Field } from './yads/components/Field/Field'
import { Input } from './yads/components/Input/Input'
import { Heading, Text } from './yads/components/Text'

const holds: Record<string, string> = {
  'fresh-keeper-rehearsal-required': 'Run a verified rehearsal for a recent backup in this vault before reviewing older copies.',
  'keeper-copy-not-confirmed': 'A backup we need to keep could not be matched to its recorded fingerprint.',
  'candidate-copy-not-confirmed': 'The older copy could not be matched to its recorded fingerprint.',
}

type Plan =
  | { status: 'held'; explanation: string; missingCopies: string[] }
  | { status: 'nothing-to-review'; missingCopies: string[] }
  | { status: 'reviewable'; stageId: string; anchor: string; plan: string; digest: string; keep: number; missingCopies: string[] }

async function review(): Promise<Plan> {
  const raw = await requestJson('/api/v1/retention-plan', {
    method: 'POST',
    timeoutMs: 14_000,
    fallbackError: 'Could not review retention.',
  })
  if (isRecord(raw)) {
    const missingCopies = Array.isArray(raw.missingCopies) && raw.missingCopies.every(isValidStageId)
      ? raw.missingCopies
      : []
    if (raw.status === 'nothing-to-review') return { status: raw.status, missingCopies }
    if (raw.status === 'held' && typeof raw.reason === 'string' && Object.hasOwn(holds, raw.reason)) {
      return { status: raw.status, explanation: holds[raw.reason]!, missingCopies }
    }
    if (raw.status === 'reviewable' && isRecord(raw.candidate) && isValidStageId(raw.candidate.stageId) &&
      isValidSha256(raw.candidate.ciphertextSHA256) && isValidSha256(raw.planSHA256) &&
      isValidStageId(raw.anchorStageId) &&
      typeof raw.keep === 'number' && Number.isInteger(raw.keep) && raw.keep >= 1 && raw.keep <= 90) {
      return {
        status: raw.status,
        stageId: raw.candidate.stageId,
        anchor: raw.anchorStageId,
        plan: raw.planSHA256,
        digest: raw.candidate.ciphertextSHA256,
        keep: raw.keep,
        missingCopies,
      }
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
  const [retireTarget, setRetireTarget] = useState<{ id: string; digest?: string }>()
  const [retiring, setRetiring] = useState(false)

  async function check() {
    if (disabled || busy) return
    setBusy(true)
    setProblem('')
    setPlan(undefined)
    setMoved('')
    try {
      setPlan(await review())
    } catch (err) {
      setProblem(err instanceof Error ? err.message : 'Could not review retention.')
    } finally {
      setBusy(false)
    }
  }

  async function confirmRetire() {
    if (!retireTarget || retiring) return
    setRetiring(true)
    setProblem('')
    try {
      const archive = await requestJson('/api/v1/staged-archive', { fallbackError: 'Could not read archive digest.' })
      const history = isRecord(archive) && Array.isArray(archive.history) ? archive.history : []
      const match = history.find((item): item is Record<string, unknown> =>
        isRecord(item) && item.stageId === retireTarget.id && isValidSha256(item.ciphertextSHA256))
      if (!match || typeof match.ciphertextSHA256 !== 'string') {
        throw new Error('Could not resolve recorded fingerprint for the missing archive.')
      }
      const next = await retireMissingArchive(retireTarget.id, match.ciphertextSHA256)
      setRetireTarget(undefined)
      onChange(next)
      setPlan(await review())
    } catch (err) {
      setProblem(err instanceof Error ? err.message : 'Could not retire missing archive entry.')
    } finally {
      setRetiring(false)
    }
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
      {plan?.missingCopies.length ? (
        <Banner type="warning" title="Skipped missing vault files">
          <div className="flex flex-col gap-2">
            <Text>The following older entries were absent from both vault and quarantine on disk:</Text>
            <ul className="flex flex-col gap-2">
              {plan.missingCopies.map(id => (
                <li key={id} className="flex flex-wrap items-center gap-2">
                  <span className="font-mono">{id}.age</span>
                  <Button type="button" size="small" appearance="secondary" disabled={disabled || retiring}
                    onClick={() => setRetireTarget({ id })}>Retire missing</Button>
                </li>
              ))}
            </ul>
          </div>
        </Banner>
      ) : null}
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
    <ConfirmDialog
      open={Boolean(retireTarget)}
      title={`Retire missing ledger entry ${retireTarget?.id ?? ''}.age?`}
      description="This marks the ledger row retired only because its encrypted file is absent from both the active vault and quarantine. No files on disk are touched."
      confirmLabel="Confirm retirement"
      busy={retiring}
      onConfirm={() => { void confirmRetire() }}
      onOpenChange={open => { if (!open) setRetireTarget(undefined) }}
    />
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
  description: string
  bytes?: number
  movedAt?: string
  keeper?: string
  canDelete?: boolean
}

export function QuarantineCloseout({ id, digest, disabled, allowDelete = false, onDeleted }: {
  id: string
  digest: string
  disabled: boolean
  allowDelete?: boolean
  onDeleted?: (next: StageArchive) => void
}) {
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<QuarantineReviewResult>()
  const [confirmOpen, setConfirmOpen] = useState(false)
  const [confirmName, setConfirmName] = useState('')
  const [deleting, setDeleting] = useState(false)
  const [deleteError, setDeleteError] = useState('')

  async function check() {
    if (disabled || busy) return
    setBusy(true)
    setResult(undefined)
    setDeleteError('')
    try {
      const data = await requestJson(`/api/v1/staged-archives/${encodeURIComponent(id)}/quarantine-review`, {
        method: 'POST',
        body: { ciphertextSHA256: digest },
        timeoutMs: 12_000,
        fallbackError: 'Could not verify the quarantined backup.',
      })
      if (!isRecord(data) || data.stageId !== id || data.ciphertextSHA256 !== digest ||
        typeof data.canDelete !== 'boolean' ||
        (data.bytes !== undefined && (typeof data.bytes !== 'number' || !Number.isSafeInteger(data.bytes) ||
          data.bytes < 1)) ||
        (data.movedAt !== undefined && (typeof data.movedAt !== 'string' || !Number.isFinite(Date.parse(data.movedAt))))) {
        throw new Error('Could not verify the quarantined backup.')
      }
      if (data.status === 'held' && typeof data.reason === 'string' && Object.hasOwn(quarantineHolds, data.reason)) {
        setResult({ description: quarantineHolds[data.reason]!, bytes: data.bytes, movedAt: data.movedAt, canDelete: false })
      } else if (data.status === 'reviewed' && isValidStageId(data.keeperStageId) &&
        data.bytes !== undefined && data.movedAt) {
        setResult({
          description: 'The quarantined copy and the required keeper files match their recorded fingerprints.',
          bytes: data.bytes,
          movedAt: data.movedAt,
          keeper: data.keeperStageId,
          canDelete: data.canDelete,
        })
      } else {
        throw new Error('Could not verify the quarantined backup.')
      }
    } catch {
      setResult({ description: 'Could not verify the quarantined backup. Refresh and try again.' })
    } finally {
      setBusy(false)
    }
  }

  async function executeDelete() {
    if (confirmName.trim() !== id + '.age' || deleting) return
    setDeleting(true)
    setDeleteError('')
    try {
      const next = await deleteQuarantinedArchive(id, digest)
      setConfirmOpen(false)
      setConfirmName('')
      onDeleted?.(next)
    } catch (err) {
      setDeleteError(err instanceof Error ? err.message : 'Could not delete quarantined archive.')
    } finally {
      setDeleting(false)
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
      {result.movedAt && <Text>Moved <time dateTime={result.movedAt}>{formatDateTime(result.movedAt)}</time>.</Text>}
      {result.keeper && <Text>Verified recovery point: {result.keeper}.age</Text>}
      <Text color="subtle">Read-only review. No files were moved or deleted.</Text>
      {allowDelete && result.canDelete && (
        <Button type="button" appearance="destructive" disabled={disabled || deleting} onClick={() => { setConfirmName(''); setDeleteError(''); setConfirmOpen(true) }}>
          Delete quarantined archive…
        </Button>
      )}
    </div>}
    <ConfirmDialog
      open={confirmOpen}
      title={`Permanently delete ${id}.age?`}
      description="This unlinks the quarantined ciphertext file and retires its ledger entry permanently. Enter the exact archive filename to confirm."
      confirmLabel="Delete permanently"
      destructive
      busy={deleting}
      disabled={confirmName.trim() !== id + '.age'}
      onConfirm={() => { void executeDelete() }}
      onOpenChange={setConfirmOpen}
    >
      <div className="flex flex-col gap-2">
        {deleteError && <Banner type="danger" title={deleteError} />}
        <Field label={`Type ${id}.age to confirm`}>
          <Input value={confirmName} autoComplete="off" spellCheck={false} onChange={e => setConfirmName(e.currentTarget.value)} />
        </Field>
      </div>
    </ConfirmDialog>
  </div>
}
