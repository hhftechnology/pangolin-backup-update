import { useEffect, useRef, useState } from 'react'
import { EncryptedBackupDownload } from './EncryptedBackupDownload'
import { ArchiveQuarantineAction, QuarantineCloseout, RetentionReview } from './RetentionReview'
import { OfflineRescue } from './OfflineRescue'
import { RescueStage } from './RescueStage'
import { RecoveryEvidence, recoveryProfileLabel } from './RecoveryEvidence'
import { CopyButton } from './CopyButton'
import { captureFailure } from './capture-failure'
import { formatBytes, formatDateTime, formatElapsedSince } from './format'
import { Link } from './yads/components/Link'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Skeleton } from './yads/components/Skeleton'
import { Heading, Text } from './yads/components/Text'
import {
  acknowledgeStageAttempt, allocateManualStage, archivePreflightReasons, checkStoredCopy,
  fetchArchivePreflight, fetchStageArchive, setArchiveProtection,
  type ArchivePreflight, type ArchiveHistoryEntry, type StageArchive, type StoredCopyStatus, type RetentionHold,
} from './stage-archive-api'

function ArchiveDigest({ digest }: { digest: string }) {
  return <div className="min-w-0">
    <Text color="subtle">Pass this encrypted file fingerprint to <code>archive verify</code> or, for a Pangolin bundle, <code>archive prepare-rescue</code> using <code>--expected-sha256</code>.</Text>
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

function FailureReason({ entry, maxArchiveBytes }: { entry: ArchiveHistoryEntry; maxArchiveBytes?: number }) {
  const failure = captureFailure(entry.failure, maxArchiveBytes)
  if (!failure) return null
  return <Text color="subtle" size="sm">{failure.message} {failure.next}</Text>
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
      <Heading id="backup-history" tabIndex={-1} className="scroll-mt-4" level={3} size="lg">Backup history</Heading>
      <Text color="subtle">Recent attempts and protected or quarantined archives. Sealing does not verify a restore. Protect a backup to keep it.</Text>
      {retentionKeep !== undefined && <Text><strong>Retention preview:</strong> Keep the newest {retentionKeep} sealed backups in this enrollment. Older entries are held unless recovery can be proven. Nothing is deleted.</Text>}
      {!entries.length ? <Text>No archive attempts recorded.</Text> : <ul className="flex flex-col gap-3">
        {entries.map(entry => <li key={entry.stageId} className="flex min-w-0 flex-col gap-3 border-t border-surface-border pt-3">
          <div className="flex flex-wrap items-center gap-2">
            <Text weight="semibold" className="font-mono wrap-anywhere">{entry.stageId}.age</Text>
            <Badge color={entry.status === 'sealed' ? 'neutral' : 'amber'}>{entry.status === 'sealed' ? 'Sealed at creation' : entry.status === 'reserved' ? 'In progress or interrupted' : 'Not confirmed'}</Badge>
            {entry.protected && <Badge color="blue">Protected</Badge>}
            {entry.quarantined && <Badge color="amber">In quarantine</Badge>}
            {entry.substatus === 'retired' && <Badge>Retired</Badge>}
          </div>
          <div className="flex min-w-0 flex-col gap-2">
            <Text color="subtle">Started <time dateTime={entry.startedAt}>{formatDateTime(entry.startedAt)}</time></Text>
            {entry.retention && !entry.quarantined && <Text color="subtle">{entry.recoveryVerifiedAt && entry.retention === 'needs-recovery-proof' ?
              'Kept: automatic cleanup is off' : retentionLabels[entry.retention]}</Text>}
            {entry.quarantineFault && <Banner type="warning" title="Quarantine location issue on disk">Inspect the vault and quarantine folders on the host before trusting this copy.</Banner>}
            {entry.substatus === 'cleanup_warning' && <Text color="subtle" size="sm">Sealed with a temporary file cleanup warning.</Text>}
            {entry.status === 'unconfirmed' && <FailureReason entry={entry} />}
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
  'pangolin-vps': {
    heading: 'Encrypted Pangolin stack backup',
    summary: 'Capture the running Pangolin database with the Compose and config files from the VPS into one encrypted recovery bundle. Pangolin keeps running.',
    reviewButton: 'Review stack backup',
    reviewHeading: 'Review stack capture',
    createButton: 'Capture and encrypt stack',
    pending: 'Capturing…',
    scope: 'Includes the Compose files, .env and config folder from the VPS’s Pangolin folder, with a live copy of its database. The recovery identity stays off the controller.',
    confirm: 'The controller signs in over SSH and only reads. It will not stop services, change DNS, or overwrite an existing file.',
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

export function StagedBackup({ readOnly = false }: { readOnly?: boolean }) {
  const [value, setValue] = useState<StageArchive>()
  const [generation, setGeneration] = useState(0)
  const [refreshing, setRefreshing] = useState(false)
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
      next => {
        if (controller.signal.aborted) return
        setValue(next)
        setRefreshing(false)
      },
      () => {
        if (controller.signal.aborted) return
        setProblem('Could not read the staged archive status.')
        setRefreshing(false)
      },
    )
    return () => controller.abort()
  }, [generation])

  const attempt = value?.attempt
  const failure = attempt?.status === 'unconfirmed' ? captureFailure(attempt.failure, value?.maxArchiveBytes) : undefined
  const inProgress = busy || allocating || protecting || Boolean(checking) || refreshing
  const writeDisabled = readOnly || inProgress || Boolean(problem)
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
    if (value?.enabled !== true || value.attempt || refreshing || problem) return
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
    if (inProgress) return
    closeReview()
    setChecked(undefined)
    setRefreshing(true)
    setProblem('')
    setGeneration(previous => previous + 1)
  }

  async function create() {
    if (writeDisabled || !review || preflight === 'failed' || preflight?.state !== 'reviewed' ||
      value?.enabled !== true || value.attempt) return
    setBusy(true)
    try {
      setValue(await fetchStageArchive('POST'))
      closeReview()
      requestAnimationFrame(() => resultHeading.current?.focus())
    } catch (err) {
      closeReview()
      setProblem(err instanceof Error ? err.message : 'The result is unknown. Refresh before taking further action.')
      // A failed attempt is still recorded, with its reason. Show it.
      try {
        setValue(await fetchStageArchive('GET'))
      } catch {
        // The problem above already says the result needs a refresh.
      }
    } finally {
      setBusy(false)
    }
  }

  async function prepareNextManual() {
    if (writeDisabled) return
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
    if (writeDisabled || value?.enabled !== true) return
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
    if (writeDisabled || !entry.ciphertextSHA256 || entry.status !== 'sealed') return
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
    if (writeDisabled || !value?.enabled) return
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
  return <div className="flex flex-col gap-4">
    <div className="flex flex-col gap-1">
      <Heading id="manual-capture" tabIndex={-1} className="scroll-mt-4" level={2} size="xl">{value?.enabled ? copy.heading : 'Manual backups'}</Heading>
      {value?.enabled && <Text color="subtle">{copy.summary}</Text>}
    </div>
    <Card padding={4} className="gap-3 sm:p-6">
      {refreshing && value && <Text role="status" color="subtle">Refreshing backup status. Showing the previous results.</Text>}
      {problem ? <>
        <Banner type="danger" title={problem}>
          {value ? 'Showing the last known backup history. Refresh before taking further action.' : 'Refresh to check whether manual backups are available.'}
        </Banner>
        <div><Button type="button" onClick={refresh} disabled={inProgress}>Refresh status</Button></div>
      </> : !value ? <div role="status" className="flex flex-col gap-2">
        <span className="sr-only">Loading backup status…</span>
        <Skeleton className="h-5 w-40" />
        <Skeleton className="h-10 w-full" />
      </div> : !value.enabled ? <>
        <Heading level={3} size="lg">No stage configured</Heading>
        <Text color="subtle">Choose a VPS, save your recovery key and enable capture in <Link href="#settings/backups">Backups &amp; schedule</Link>.</Text>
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
            failure ? <Banner type="danger" title="The backup did not finish, so it is not confirmed">{failure.message} {failure.next} Check the private vault before preparing another manual backup.</Banner> :
            <Banner type="warning" title="Do not retry this stage automatically">The operation may still be running, or the result may not have been recorded. Check the private vault before preparing another manual backup.</Banner>}
        <div className="flex flex-wrap gap-2">
          <Button type="button" appearance="secondary" onClick={refresh} disabled={inProgress}>Refresh status</Button>
          {attempt.status === 'unconfirmed' && !attempt.reviewedAt && (
            <Button type="button" appearance="secondary" onClick={() => { void acknowledgeCurrent() }} disabled={writeDisabled}>
              {allocating ? 'Recording review…' : 'Mark reviewed'}
            </Button>
          )}
          {value.canAllocateNext && (
            <Button type="button" className="h-auto min-h-8 whitespace-normal" onClick={() => { void prepareNextManual() }} disabled={writeDisabled}>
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
                {preflight.source !== 'staged' && <Text>Capture verifies a standalone SQLite snapshot before encryption. The final size is unknown until capture.</Text>}
                <Text color="subtle">Free space, vault write access, and successful recovery are not proven by this review.</Text>
              </>}
        </div>}
        <div className="flex flex-wrap gap-2">
          {review ? <>
            {preflight && preflight !== 'failed' && preflight.state === 'reviewed' &&
              <Button type="button" disabled={writeDisabled} onClick={() => { void create() }}>{busy ? copy.pending : copy.createButton}</Button>}
            {(preflight === 'failed' || (preflight && preflight.state === 'blocked')) &&
              <Button type="button" onClick={() => { void openReview() }}>Check again</Button>}
            <Button type="button" disabled={busy} appearance="secondary" onClick={() => { closeReview(); requestAnimationFrame(() => reviewHeading.current?.focus()) }}>Back</Button>
          </> : <Button type="button" disabled={refreshing} onClick={() => { void openReview() }}>{copy.reviewButton}</Button>}
        </div>
      </>}
    </Card>
    {value && <ArchiveHistory
      entries={value.history}
      disabled={writeDisabled}
      onToggle={entry => { void toggleProtection(entry) }}
      checked={checked}
      checking={checking}
      retentionKeep={value.retentionKeep}
      onEvidence={setValue}
      allowQuarantine={value.retentionQuarantineAvailable === true}
      allowDelete={value.quarantineDeleteAvailable === true}
      onCheck={value.enabled ? entry => { void checkCopy(entry) } : undefined}
    />}
    {value?.enabled && value.retentionReviewAvailable && <RetentionReview allowQuarantine={value.retentionQuarantineAvailable === true} onChange={setValue} disabled={writeDisabled} />}
  </div>
}
