import { useState } from 'react'
import { isRecord, isValidSha256, requestJson } from './api'
import { CopyButton } from './CopyButton'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Field } from './yads/components/Field'
import { FileInput } from './yads/components/FileInput'
import { Text } from './yads/components/Text'
import { crowdSecRecoveryProfile, fetchStageArchive, transportRecoveryProfile, type RecoveryProfile, type ArchiveHistoryEntry, type StageArchive } from './stage-archive-api'

type StageBinding = { stageJobId: string; stageReviewSha256: string }

type Challenge = {
  nonce: string
  scope: string
  archiveSha256: string
  issuedAt: number
  expiresAt: number
  profile?: typeof transportRecoveryProfile
  stageJobId?: string
  stageReviewSha256?: string
}

export function recoveryProfileLabel(profile?: RecoveryProfile) {
  return profile === transportRecoveryProfile ? 'HTTPS, Gerbil and Newt, without CrowdSec' : 'HTTPS, Gerbil, Newt and CrowdSec'
}

function seconds(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value > 0
}

function challenge(value: unknown, digest: string, profile: RecoveryProfile, stage?: StageBinding): value is Challenge {
  return isRecord(value) && isValidSha256(value.nonce) &&
    isValidSha256(value.scope) && value.archiveSha256 === digest &&
    (profile === transportRecoveryProfile ? value.profile === transportRecoveryProfile : value.profile === undefined) &&
    value.stageJobId === stage?.stageJobId && value.stageReviewSha256 === stage?.stageReviewSha256 &&
    seconds(value.issuedAt) && seconds(value.expiresAt) && value.expiresAt > value.issuedAt &&
    value.expiresAt - value.issuedAt <= 1200
}

async function writeEvidence(entry: ArchiveHistoryEntry, action: 'recovery-challenge' | 'recovery-receipt', body: unknown) {
  return requestJson(`/api/v1/staged-archives/${encodeURIComponent(entry.stageId)}/${action}`, {
    method: 'POST',
    body,
    timeoutMs: 12_000,
    fallbackError: 'The controller did not confirm the request.',
  })
}

function downloadChallenge(id: string, value: Challenge) {
  const url = URL.createObjectURL(new Blob([JSON.stringify(value, null, 2) + '\n'], { type: 'application/json' }))
  const a = document.createElement('a')
  a.href = url
  a.download = `${id}-recovery-challenge.json`
  a.click()
  window.setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export function RecoveryEvidence({ entry, disabled, onVerified, stage }: {
  entry: ArchiveHistoryEntry; disabled: boolean; onVerified: (next: StageArchive) => void; stage?: StageBinding
}) {
  const [busy, setBusy] = useState(false)
  const [issued, setIssued] = useState<Challenge>()
  const [file, setFile] = useState<File>()
  const [problem, setProblem] = useState('')
  const [notice, setNotice] = useState('')
  const inputId = `recovery-receipt-${entry.stageId}${stage ? `-${stage.stageJobId}` : ''}`
  const profile = entry.recoveryProfile ?? crowdSecRecoveryProfile

  async function issue(replace = false) {
    const digest = entry.ciphertextSHA256
    if (!digest || busy || disabled) return
    setProblem('')
    setNotice('')
    setBusy(true)
    try {
      const result = await writeEvidence(entry, 'recovery-challenge', { ciphertextSHA256: digest, ...stage, ...(replace ? { replace: true } : {}) })
      if (!challenge(result, digest, profile, stage)) throw new Error('The controller returned an invalid recovery challenge.')
      setIssued(result)
      downloadChallenge(entry.stageId, result)
      setNotice(replace ? 'Replacement challenge downloaded.' : 'Challenge downloaded. You can download it again until its original expiry.')
    } catch (err) {
      setProblem(err instanceof Error ? err.message : 'Could not download a recovery challenge.')
    } finally { setBusy(false) }
  }

  async function cancelChallenge() {
    if (busy || disabled) return
    setProblem('')
    setNotice('')
    setBusy(true)
    try {
      await requestJson(`/api/v1/staged-archives/${encodeURIComponent(entry.stageId)}/recovery-challenge`, {
        method: 'DELETE',
        fallbackError: 'Could not cancel active recovery challenge.',
      })
      setIssued(undefined)
      setNotice('Pending recovery challenge cancelled.')
    } catch (err) {
      setProblem(err instanceof Error ? err.message : 'Could not cancel active recovery challenge.')
    } finally {
      setBusy(false)
    }
  }

  async function submit(event: React.FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const digest = entry.ciphertextSHA256
    if (!file || busy || disabled || !digest) return
    const form = event.currentTarget
    setProblem('')
    setNotice('')
    setBusy(true)
    try {
      if (file.size === 0 || file.size > 8192) throw new Error('Choose a JSON rehearsal receipt no larger than 8 KiB.')
      let raw: unknown
      try { raw = JSON.parse(await file.text()) } catch { throw new Error('Choose a valid JSON rehearsal receipt.') }
      const receipt = isRecord(raw) && Object.hasOwn(raw, 'receipt') ? raw.receipt : raw
      if (!isRecord(receipt) || receipt.profile !== profile || !challenge(receipt.challenge, digest, profile, stage) ||
        !seconds(receipt.completedAt) || typeof receipt.signature !== 'string' || !/^[0-9a-f]{128}$/.test(receipt.signature)) {
        throw new Error('This file is not a rehearsal receipt for the selected backup.')
      }
      const result = await writeEvidence(entry, 'recovery-receipt', receipt)
      if (!isRecord(result) || result.profile !== profile || result.completedAt !== receipt.completedAt) {
        throw new Error('The controller did not confirm the receipt. Refresh before retrying.')
      }
      form.reset()
      setFile(undefined)
      setIssued(undefined)
      setNotice('Isolated rehearsal receipt recorded. This does not approve cutover.')
      try { onVerified(await fetchStageArchive('GET')) } catch { setNotice('Receipt recorded. Refresh to see the rehearsal date.') }
    } catch (err) {
      setProblem(err instanceof Error ? err.message : 'Could not record the rehearsal receipt.')
    } finally { setBusy(false) }
  }

  return <details className="flex min-w-0 flex-col gap-2">
    <summary className="cursor-pointer">{stage ? 'Verify isolated services for this job' : 'Recovery evidence'}</summary>
    {stage && <Text color="subtle">The job-specific challenge binds this staged copy. The isolated rehearsal still runs on your recovery workstation.</Text>}
    <Text color="subtle">Required checks: {recoveryProfileLabel(profile)}.</Text>
    <Text color="subtle">Download the one-time challenge, run the isolated rehearsal on your recovery machine, then upload its signed JSON report. Do not upload keys or backup files.</Text>
    <div className="flex flex-wrap gap-2">
      <Button type="button" appearance="secondary" onClick={() => { void issue(false) }} disabled={disabled || busy}
        aria-label={stage ? 'Download challenge for this staging job' : `Download recovery challenge for ${entry.stageId}.age`}>Download challenge</Button>
      {issued && (
        <>
          <Button type="button" appearance="secondary" onClick={() => { void issue(true) }} disabled={disabled || busy}>Replace challenge</Button>
          <Button type="button" appearance="secondary" onClick={() => { void cancelChallenge() }} disabled={disabled || busy}>Cancel challenge</Button>
          <CopyButton value={issued.nonce} label="Copy nonce" ariaLabel="Copy challenge nonce" />
        </>
      )}
    </div>
    {issued && <Text color="subtle">Expires at <time dateTime={new Date(issued.expiresAt * 1000).toISOString()}>{new Date(issued.expiresAt * 1000).toLocaleTimeString()}</time>.</Text>}
    <form onSubmit={event => { void submit(event) }} className="flex min-w-0 flex-col items-start gap-2">
      <Field className="min-w-0" label="Signed rehearsal report">
        <FileInput id={inputId} accept=".json,application/json" disabled={disabled || busy} value={file ? [file] : []}
          onValueChange={selection => setFile(selection[0])} />
      </Field>
      <Button type="submit" appearance="secondary" disabled={disabled || busy || !file}>{stage ? 'Record this job’s rehearsal receipt' : 'Record rehearsal receipt'}</Button>
    </form>
    {problem && <Banner type="danger" title={problem} />}
    {notice && <Text role="status">{notice}</Text>}
  </details>
}
