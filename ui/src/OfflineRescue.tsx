import { useRef, useState } from 'react'
import { CopyButton } from './CopyButton'
import { Field } from './yads/components/Field'
import { FileInput } from './yads/components/FileInput'
import { Text } from './yads/components/Text'

function matchesRescueReport(value: unknown, digest: string, stage: "review" | "prepare"): boolean {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return false
  const data = value as Record<string, unknown>
  const prepared = stage === "prepare"
  return data.dryRun === !prepared && data.ciphertextSHA256 === digest &&
    data.destinationAbsent === !prepared && data.destinationPrepared === prepared &&
    typeof data.bundleFiles === 'number' && Number.isSafeInteger(data.bundleFiles) && data.bundleFiles > 0 &&
    typeof data.bundleBytes === 'number' && Number.isSafeInteger(data.bundleBytes) && data.bundleBytes > 0
}

export function OfflineRescue({ archiveId, digest }: { archiveId: string; digest: string }) {
  const [result, setResult] = useState('')
  const [preparedResult, setPreparedResult] = useState('')
  const preparedVersion = useRef(0)
  const version = useRef(0)
  if (!/^[a-z0-9][a-z0-9_-]{0,62}$/.test(archiveId) || !/^[0-9a-f]{64}$/.test(digest)) return null
  const command = [
    'pangolin-backup archive prepare-rescue --dry-run',
    `--archive "./${archiveId}.age" --expected-sha256 "${digest}"`,
    '--identity-file "$RECOVERY_IDENTITY_FILE" --destination "$NEW_RESCUE_DIRECTORY"',
  ].join(' \\\n  ')

  async function check(file: File | undefined, stage: "review" | "prepare") {
    const active = stage === "prepare" ? preparedVersion : version
    const setMessage = stage === "prepare" ? setPreparedResult : setResult
    const request = ++active.current
    setMessage('')
    if (!file) return
    let match = false
    if (file.size > 0 && file.size <= 4096) {
      try {
        const value: unknown = JSON.parse(await file.text())
        match = matchesRescueReport(value, digest, stage)
      } catch { /* A malformed or unreadable file cannot match. */ }
    }
    if (request !== active.current) return
    if (stage === "prepare") {
      setMessage(match
        ? 'This local report says the matching bundle was staged. It is unsigned. No service startup, route checks, or cutover were verified.'
        : 'This file is not a matching preparation report for this backup.')
      return
    }
    setMessage(match
      ? 'The local report matches this backup fingerprint. It is unsigned and does not verify a restore or approve cutover.'
      : 'This file is not a matching Quick Rescue dry-run report for this backup.')
  }

  return <details className="min-w-0 max-w-full" aria-label={`Offline Quick Rescue for ${archiveId}.age`}>
    <summary className="cursor-pointer">Plan offline Quick Rescue</summary>
    <div className="flex min-w-0 flex-col gap-2">
      <Text color="subtle">On a trusted Linux recovery machine, use the selected encrypted copy. Set RECOVERY_IDENTITY_FILE to the local key file and NEW_RESCUE_DIRECTORY to a new absolute path under a private directory. Do not share the key.</Text>
      <code className="block whitespace-pre-wrap wrap-anywhere select-text">{command}</code>
      <div><CopyButton value={command} label="Copy dry-run command" ariaLabel={`Copy dry-run command for ${archiveId}`} /></div>
      <Text color="subtle">The dry run checks the encrypted bundle and SQLite using private scratch. It does not prepare the destination or start services.</Text>
      <Field className="min-w-0" label="Check the dry-run JSON report locally (optional)">
        <FileInput id={`offline-rescue-report-${archiveId}`} accept=".json,application/json"
          onValueChange={selection => { void check(selection[0], "review") }} />
      </Field>
      <Text color="subtle">The browser does not upload this file.</Text>
      {result && <Text role="status">{result}</Text>}
      <details className="min-w-0 max-w-full">
        <summary className="cursor-pointer">Prepare the offline destination</summary>
        <div className="flex min-w-0 flex-col gap-2">
          <Text color="subtle">Run this only after choosing a new private directory on the recovery machine. It writes the restored files there and does not start services.</Text>
          <code className="block whitespace-pre-wrap wrap-anywhere select-text">{command.replace(' --dry-run', ' --json')}{' > preparation.json'}</code>
          <div><CopyButton value={`${command.replace(' --dry-run', ' --json')} > preparation.json`} label="Copy prepare command" ariaLabel={`Copy prepare command for ${archiveId}`} /></div>
          <Field className="min-w-0" label="Check the preparation JSON locally (optional)">
            <FileInput id={`offline-rescue-prepared-${archiveId}`} accept=".json,application/json"
              onValueChange={selection => { void check(selection[0], "prepare") }} />
          </Field>
          <Text color="subtle">This file stays in the browser. Submit signed recovery evidence separately after a rehearsal.</Text>
          {preparedResult && <Text role="status">{preparedResult}</Text>}
        </div>
      </details>
    </div>
  </details>
}
