import { useState } from 'react'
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

export function RetentionReview({ disabled }: { disabled: boolean }) {
  const [busy, setBusy] = useState(false)
  const [plan, setPlan] = useState<Plan>()
  const [problem, setProblem] = useState('')
  async function check() {
    if (disabled || busy) return
    setBusy(true)
    setProblem('')
    setPlan(undefined)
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
      </div>}
    </Card>
  </section>
}
