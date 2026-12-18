import { useEffect, useRef, useState } from 'react'
import { EncryptedBackupDownload } from './EncryptedBackupDownload'
import { ArchiveQuarantineAction, QuarantineCloseout, RetentionReview } from './RetentionReview'
import { OfflineRescue } from './OfflineRescue'
import { RescueStage } from './RescueStage'
import { RecoveryEvidence, recoveryProfileLabel } from './RecoveryEvidence'
import { CopyButton } from './CopyButton'
import { formatBytes, formatDateTime, formatElapsedSince } from './format'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Heading, Text } from './yads/components/Text'
import {
  acknowledgeStageAttempt, allocateManualStage, archivePreflightReasons, checkStoredCopy,
  fetchArchivePreflight, fetchStageArchive, setArchiveProtection,
  type ArchivePreflight, type ArchiveHistoryEntry, type StageArchive, type StoredCopyStatus, type RetentionHold,
} from './stage-archive-api'

function ArchiveDigest({ digest }: { digest: string }) {
  return <div className="min-w-0">
    <Text color="subtle">Encrypted file SHA-256. Pass this as --expected-sha256 to archive prepare-rescue for a Pangolin bundle, or to archive verify to check only.</Text>
    <div className="flex flex-wrap items-center gap-2 pt-1">
      <code className="block wrap-anywhere">{digest}</code>
      <CopyButton value={digest} label="Copy SHA-256" ariaLabel="Copy encrypted SHA-256" />
    </div>
  </div>
}

const storedCopyLabels: Record<StoredCopyStatus, string> = {
  matches: 'Encrypted bytes match. Restore not tested.',
  changed: 'Stored file does not match its fingerprint.',
  missing: 'No matching archive filename in this vault.',
  unavailable: 'Could not verify the stored copy.',
}

const retentionLabels: Record<RetentionHold, string> = {
  protected: 'Kept: protected',
  unconfirmed: 'Kept: no confirmed fingerprint',
  unscoped: 'Kept: outside this enrollment',
  retired: 'Retired: confirmed missing from vault',
  'retired-scope': 'Kept: previous enrollment (read-only export)',
  recent: 'Kept: recent backup',
  'needs-recovery-proof': 'Kept: verified recovery required',
}

function ArchiveHistory({ entries, disabled, onToggle, onCheck, checked, checking, retentionKeep, onEvidence, allowQuarantine, allowDelete }: {
  entries: ArchiveHistoryEntry[]
  disabled: boolean
  onToggle: (entry: ArchiveHistoryEntry) => void
  onCheck?: (entry: ArchiveHistoryEntry) => void
  checked?: { id: string; status: StoredCopyStatus }
  checking?: string
  retentionKeep?: number
  onEvidence: (next: StageArchive) => void
  allowQuarantine: boolean
  allowDelete: boolean
}) {
  return <section aria-labelledby="backup-history">
    <Card padding={4} className="gap-3 sm:p-6">
      <Heading id="backup-history" level={3} size="lg">Backup history</Heading>
      <Text color="subtle">Recent attempts plus any protected or quarantined archives on this controller. Sealed does not mean restore-tested. Protection marks a backup to keep; no files are deleted here.</Text>
      {retentionKeep !== undefined && <Text><strong>Retention preview:</strong> Keep the newest {retentionKeep} sealed backups in this enrollment. Older entries are held unless recovery can be proven. Nothing is deleted.</Text>}
      {!entries.length ? <Text>No archive attempts recorded.</Text> : <ul className="flex flex-col gap-3">
        {entries.map(entry => <li key={entry.stageId} className="flex flex-wrap items-start justify-between gap-2">
          <div className="min-w-0">
            <Text weight="semibold" className="wrap-anywhere">{entry.stageId}.age</Text>
            <Text color="subtle">Started <time dateTime={entry.startedAt}>{formatDateTime(entry.startedAt)}</time></Text>
            {entry.retention && !entry.quarantined && <Text color="subtle">{entry.recoveryVerifiedAt && entry.retention === 'needs-recovery-proof' ?
              'Kept: automatic cleanup is off' : retentionLabels[entry.retention]}</Text>}
            {entry.quarantineFault && <Banner type="warning" title="Quarantine location issue on disk">Inspect the vault and quarantine folders on the host before trusting this copy.</Banner>}
            {entry.substatus === 'cleanup_warning' && <Text color="subtle" size="sm">Sealed with a temporary file cleanup warning.</Text>}
            {entry.recoveryVerifiedAt && <Text color="subtle">Isolated rehearsal verified on{' '}
              <time dateTime={entry.recoveryVerifiedAt}>{formatDateTime(entry.recoveryVerifiedAt)}</time>.
              Verified profile: {recoveryProfileLabel(entry.recoveryProfile)}. This is not a current vault or cutover check.</Text>}
            {entry.rescueStageAvailable && entry.ciphertextSHA256 &&
              <RescueStage key={`stage-${entry.ciphertextSHA256}`} entry={entry} digest={entry.ciphertextSHA256} disabled={disabled} onVerified={onEvidence} />}
            {entry.offlineRescueAvailable && entry.ciphertextSHA256 &&
              <OfflineRescue key={entry.ciphertextSHA256} archiveId={entry.stageId} digest={entry.ciphertextSHA256} />}
            {entry.recoveryEvidenceAvailable && <RecoveryEvidence entry={entry} disabled={disabled} onVerified={onEvidence} />}
            {entry.ciphertextSHA256 && <details>
              <summary className="cursor-pointer">Archive identity</summary>
              <ArchiveDigest digest={entry.ciphertextSHA256} />
            </details>}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Badge>{entry.status === 'sealed' ? 'Sealed at creation' : entry.status === 'reserved' ? 'In progress or interrupted' : 'Not confirmed'}</Badge>
            {entry.protected && <Badge>Protected</Badge>}
            {entry.quarantined && <Badge>In quarantine</Badge>}
            {entry.substatus === 'retired' && <Badge>Retired</Badge>}
            {allowQuarantine && entry.quarantined && entry.ciphertextSHA256 && <ArchiveQuarantineAction id={entry.stageId}
              digest={entry.ciphertextSHA256} disabled={disabled} onChange={onEvidence} />}
            {allowQuarantine && entry.quarantined && entry.ciphertextSHA256 && <QuarantineCloseout id={entry.stageId} digest={entry.ciphertextSHA256} disabled={disabled} allowDelete={allowDelete} onDeleted={onEvidence} />}
            {!entry.quarantined && entry.status === 'sealed' && entry.substatus !== 'retired' && entry.ciphertextSHA256 && <Button
              type="button" appearance="secondary" disabled={disabled}
              aria-label={`${entry.protected ? 'Remove protection for' : 'Protect'} ${entry.stageId}.age`}
              onClick={() => onToggle(entry)}>
              {entry.protected ? 'Remove protection' : 'Protect backup'}
            </Button>}
            {onCheck && !entry.quarantined && entry.status === 'sealed' && entry.substatus !== 'retired' && entry.ciphertextSHA256 && <Button
              type="button" appearance="secondary" disabled={disabled}
              aria-label={`Check stored copy of ${entry.stageId}.age`}
              onClick={() => onCheck(entry)} aria-busy={checking === entry.stageId}>{checking === entry.stageId ? 'Checking…' : 'Check stored copy'}</Button>}
            {entry.encryptedExportAvailable && <EncryptedBackupDownload entry={entry} disabled={disabled} />}
            {checked?.id === entry.stageId && <Text role="status">{storedCopyLabels[checked.status]}</Text>}
          </div>
        </li>)}
      </ul>}
    </Card>
  </section>
}

const archiveCopy = {
  staged: {
    heading: 'Staged encrypted backup',
    summary: 'Seal an operator-prepared, consistent copy into the private vault. This does not capture a live database or run a restore.',
    reviewButton: 'Review stage',
    reviewHeading: 'Review archive creation',
    createButton: 'Create encrypted archive',
    pending: 'Sealing…',
    scope: 'Only the configured staged copy is in scope. The recovery identity stays off the controller.',
    confirm: 'Confirm this is a consistent staged copy. The controller will not contact a server, change DNS, or replace an existing file.',
  },
  'pangolin-sqlite': {
    heading: 'Encrypted Pangolin database backup',
    summary: 'Capture the running Pangolin SQLite database into the encrypted vault. This excludes Compose configuration, keys, certificates, and all other services.',
    reviewButton: 'Review database backup',
    reviewHeading: 'Review database capture',
    createButton: 'Capture and encrypt database',
    pending: 'Capturing…',
    scope: 'Capture only the configured Pangolin database. The recovery identity stays off the controller.',
    confirm: 'The controller will not stop services, change DNS, or overwrite an existing file.',
  },
  'pangolin-bundle': {
    heading: 'Encrypted Pangolin recovery bundle',
    summary: 'Capture the running Pangolin SQLite database and seal it with the prepared Compose and recovery files. This does not discover or snapshot other services.',
    reviewButton: 'Review recovery bundle',
    reviewHeading: 'Review bundle capture',
    createButton: 'Capture and encrypt bundle',
    pending: 'Capturing…',
    scope: 'Includes only the configured Pangolin database and files in the approved recovery stage.',
    confirm: 'Confirm that the prepared files match this deployment and that any other database copies were made offline. No services will be stopped, no DNS changed, and no existing file replaced.',
  },
} as const

export function StagedBackup() {
  const [value, setValue] = useState<StageArchive>()
  const [generation, setGeneration] = useState(0)
  const [problem, setProblem] = useState('')
  const [review, setReview] = useState(false)
  const [preflight, setPreflight] = useState<ArchivePreflight | 'failed'>()
  const reviewRequest = useRef<AbortController | undefined>(undefined)
  const [busy, setBusy] = useState(false)
  const [allocating, setAllocating] = useState(false)
  const [protecting, setProtecting] = useState(false)
  const [checking, setChecking] = useState<string>()
  const [checked, setChecked] = useState<{ id: string; status: StoredCopyStatus }>()
  const [nowMs, setNowMs] = useState(Date.now)
  const reviewHeading = useRef<HTMLHeadingElement>(null)
  const resultHeading = useRef<HTMLHeadingElement>(null)

  useEffect(() => {
    const controller = new AbortController()
    fetchStageArchive('GET', controller.signal).then(
      next => { if (!controller.signal.aborted) setValue(next) },
      () => { if (!controller.signal.aborted) setProblem('Could not read the staged archive status.') },
    )
    return () => controller.abort()
  }, [generation])

  const attempt = value?.attempt
  const isReserved = attempt?.status === 'reserved'
  useEffect(() => {
    if (!isReserved) return
    const timer = window.setInterval(() => {
      setNowMs(Date.now())
      if (document.visibilityState === 'visible') {
        setGeneration(previous => previous + 1)
      }
    }, 3000)
    return () => window.clearInterval(timer)
  }, [isReserved])

  useEffect(() => () => reviewRequest.current?.abort(), [])

  function closeReview() {
    reviewRequest.current?.abort()
    reviewRequest.current = undefined
    setReview(false)
    setPreflight(undefined)
  }

  async function openReview() {
    if (value?.enabled !== true || value.attempt) return
    reviewRequest.current?.abort()
    const controller = new AbortController()
    reviewRequest.current = controller
    setReview(true)
    setPreflight(undefined)
    requestAnimationFrame(() => reviewHeading.current?.focus())
    try {
      const data = await fetchArchivePreflight(controller.signal)
      if (data.stageId !== value.stageId || data.source !== value.source) throw new Error('The enrollment changed')
      if (!controller.signal.aborted) setPreflight(data)
    } catch {
      if (!controller.signal.aborted) setPreflight('failed')
    }
  }

  function refresh() {
    if (protecting || checking || busy || allocating) return
    setProblem('')
    closeReview()
    setChecked(undefined)
    setValue(undefined)
    setGeneration(previous => previous + 1)
  }

  async function create() {
    if (busy || protecting || checking || allocating || !review || preflight === 'failed' || preflight?.state !== 'reviewed' ||
      value?.enabled !== true || value.attempt) return
    setBusy(true)
    try {
      setValue(await fetchStageArchive('POST'))
      closeReview()
      requestAnimationFrame(() => resultHeading.current?.focus())
    } catch (err) {
      closeReview()
      setProblem(err instanceof Error ? err.message : 'The result is unknown. Refresh before taking further action.')
    } finally {
      setBusy(false)
    }
  }

  async function prepareNextManual() {
    if (busy || allocating || protecting || checking || problem) return
    setAllocating(true)
    try {
      setValue(await allocateManualStage())
      closeReview()
    } catch (err) {
      setProblem(err instanceof Error ? err.message : 'Could not prepare another manual backup slot.')
    } finally {
      setAllocating(false)
    }
  }

  async function acknowledgeCurrent() {
    if (busy || allocating || protecting || checking || problem || value?.enabled !== true) return
    setAllocating(true)
    try {
      setValue(await acknowledgeStageAttempt(value.stageId))
    } catch (err) {
      setProblem(err instanceof Error ? err.message : 'Could not mark the unconfirmed attempt reviewed.')
    } finally {
      setAllocating(false)
    }
  }

  async function toggleProtection(entry: ArchiveHistoryEntry) {
    if (busy || protecting || checking || problem || !entry.ciphertextSHA256 || entry.status !== 'sealed') return
    setProtecting(true)
    try {
      setValue(await setArchiveProtection(entry, !entry.protected))
    } catch (err) {
      setProblem(err instanceof Error ? err.message : 'Could not confirm backup protection. Refresh before trying again.')
    } finally {
      setProtecting(false)
    }
  }

  async function checkCopy(entry: ArchiveHistoryEntry) {
    if (busy || protecting || checking || problem || !value?.enabled) return
    setChecking(entry.stageId)
    setChecked(undefined)
    try {
      setChecked({ id: entry.stageId, status: await checkStoredCopy(entry) })
    } catch (err) {
      setProblem(err instanceof Error ? err.message : 'Could not check the stored copy.')
    } finally {
      setChecking(undefined)
    }
  }

  const copy = archiveCopy[value?.enabled ? value.source : 'staged']
  return <div className="flex max-w-240 flex-col gap-4">
    <Card padding={4} className="gap-2 sm:p-6">
      <Heading level={2} size="xl">{copy.heading}</Heading>
      <Text color="subtle">{copy.summary}</Text>
    </Card>
    <Card padding={4} className="gap-4 sm:p-6">
      {problem ? <>
        <Banner type="danger" title={problem} />
        <div><Button type="button" onClick={refresh} disabled={protecting || Boolean(checking) || busy || allocating}>Refresh status</Button></div>
      </> : !value ? <Text role="status">Loading backup status…</Text> : !value.enabled ? <>
        <Heading level={3} size="lg">No stage configured</Heading>
        <Text color="subtle">An administrator must configure a private stage, vault, and public age recipient on this controller.</Text>
      </> : attempt ? <>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Heading ref={resultHeading} tabIndex={-1} level={3} size="lg">Archive result</Heading>
          <Badge>{attempt.status === 'sealed' ? 'Sealed, not restore-tested' : attempt.status === 'reserved' ? `Running (started ${formatElapsedSince(attempt.startedAt, nowMs)})` : 'Not confirmed'}</Badge>
        </div>
        <Text className="wrap-anywhere">{value.archiveName}</Text>
        {attempt.ciphertextSHA256 && <ArchiveDigest digest={attempt.ciphertextSHA256} />}
        {attempt.status === 'sealed' ?
          <Text color="subtle">The encrypted archive was written. Verify and restore it separately with the off-host recovery identity before relying on it.</Text> :
          attempt.status === 'reserved' ?
            <Text color="subtle" role="status">Capture in progress (started {formatElapsedSince(attempt.startedAt, nowMs)}). Automatically checking every 3 seconds.</Text> :
            <Banner type="warning" title="Do not retry this stage automatically">The operation may still be running, or the result may not have been recorded. Check the private vault before preparing another manual backup.</Banner>}
        <div className="flex flex-wrap gap-2">
          <Button type="button" appearance="secondary" onClick={refresh} disabled={protecting || Boolean(checking) || busy || allocating}>Refresh status</Button>
          {attempt.status === 'unconfirmed' && !attempt.reviewedAt && (
            <Button type="button" appearance="secondary" onClick={() => { void acknowledgeCurrent() }} disabled={busy || allocating}>
              {allocating ? 'Recording review…' : 'Mark reviewed'}
            </Button>
          )}
          {value.canAllocateNext && (
            <Button type="button" onClick={() => { void prepareNextManual() }} disabled={busy || allocating}>
              {allocating ? 'Preparing next slot…' : 'Prepare another manual backup'}
            </Button>
          )}
        </div>
      </> : <>
        <Heading ref={reviewHeading} tabIndex={-1} level={3} size="lg">{review ? copy.reviewHeading : 'Ready to archive'}</Heading>
        <Text className="wrap-anywhere">{value.stageId} → {value.archiveName}</Text>
        <Text color="subtle">{review ? copy.confirm : copy.scope}</Text>
        {review && <div role="status" aria-label="Read-only backup review" className="flex flex-col gap-2">
          {!preflight ? <Text>Checking the enrolled source and vault…</Text> :
            preflight === 'failed' ? <Banner type="warning" title="Could not review the backup" /> :
            preflight.state === 'blocked' ?
              <Banner type="warning" title="Capture is blocked">{preflight.reason && archivePreflightReasons[preflight.reason]}</Banner> : <>
                <Badge>Read-only review</Badge>
                <Text>The archive filename was absent in the private vault. No backup was started.</Text>
                {preflight.preparedEntries !== undefined && <Text>Prepared files and folders: {preflight.preparedEntries} entries, {preflight.preparedBytes.toLocaleString()} bytes before encryption.</Text>}
                {preflight.sizeWarning && preflight.maxBytes && (
                  <Banner type="warning" title="Approaching configured archive limit">
                    Prepared files use {formatBytes(preflight.preparedBytes)} of the {formatBytes(preflight.maxBytes)} archive ceiling. Raise PABU_MAX_ARCHIVE_MB if needed.
                  </Banner>
                )}
                {preflight.stackStageStale && (
                  <Banner type="warning" title="Prepared stack stage files are older than threshold">
                    {preflight.stackUpdatedAt ? `Newest file modified ${formatDateTime(preflight.stackUpdatedAt)}. Refresh the staged Compose/Traefik files if configuration changed.` : 'Refresh the staged Compose/Traefik files if configuration changed.'}
                  </Banner>
                )}
                {preflight.source !== 'staged' && <Text>The SQLite header and sidecar layout were checked. The live snapshot size has not been measured.</Text>}
                <Text color="subtle">Free space, vault write access, and successful recovery are not proven by this review.</Text>
              </>}
        </div>}
        <div className="flex flex-wrap gap-2">
          {review ? <>
            {preflight && preflight !== 'failed' && preflight.state === 'reviewed' &&
              <Button type="button" disabled={busy || protecting || Boolean(checking)} onClick={() => { void create() }}>{busy ? copy.pending : copy.createButton}</Button>}
            {(preflight === 'failed' || (preflight && preflight.state === 'blocked')) &&
              <Button type="button" onClick={() => { void openReview() }}>Check again</Button>}
            <Button type="button" disabled={busy} appearance="secondary" onClick={() => { closeReview(); requestAnimationFrame(() => reviewHeading.current?.focus()) }}>Back</Button>
          </> : <Button type="button" onClick={() => { void openReview() }}>{copy.reviewButton}</Button>}
        </div>
      </>}
    </Card>
    {value && <ArchiveHistory
      entries={value.history}
      disabled={busy || allocating || protecting || Boolean(checking) || problem !== ''}
      onToggle={entry => { void toggleProtection(entry) }}
      checked={checked}
      checking={checking}
      retentionKeep={value.retentionKeep}
      onEvidence={setValue}
      allowQuarantine={value.retentionQuarantineAvailable === true}
      allowDelete={value.quarantineDeleteAvailable === true}
      onCheck={value.enabled ? entry => { void checkCopy(entry) } : undefined}
    />}
    {value?.enabled && value.retentionReviewAvailable && <RetentionReview allowQuarantine={value.retentionQuarantineAvailable === true} onChange={setValue} disabled={busy || allocating || protecting || Boolean(checking) || problem !== ''} />}
  </div>
}
