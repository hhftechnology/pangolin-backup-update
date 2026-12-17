import { useRef, useState } from 'react'
import { Input } from './yads/components/Input/Input'
import { Text } from './yads/components/Text'

function matchesDryRun(value: unknown, digest: string): boolean {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return false
  const data = value as Record<string, unknown>
  return data.dryRun === true && data.ciphertextSHA256 === digest &&
    data.destinationAbsent === true && data.destinationPrepared === false &&
    typeof data.bundleFiles === 'number' && Number.isSafeInteger(data.bundleFiles) && data.bundleFiles > 0 &&
    typeof data.bundleBytes === 'number' && Number.isSafeInteger(data.bundleBytes) && data.bundleBytes > 0
}

export function OfflineRescue({ archiveId, digest }: { archiveId: string; digest: string }) {
  const [result, setResult] = useState('')
  const version = useRef(0)
  if (!/^[a-z0-9][a-z0-9_-]{0,62}$/.test(archiveId) || !/^[0-9a-f]{64}$/.test(digest)) return null
  const command = [
    'pangolin-backup archive prepare-rescue --dry-run',
    `--archive "./${archiveId}.age" --expected-sha256 "${digest}"`,
    '--identity-file "$RECOVERY_IDENTITY_FILE" --destination "$NEW_RESCUE_DIRECTORY"',
  ].join(' \\\n  ')

  async function check(file: File | undefined) {
    const request = ++version.current
    setResult('')
    if (!file) return
    let match = false
    if (file.size > 0 && file.size <= 4096) {
      try {
        const value: unknown = JSON.parse(await file.text())
        match = matchesDryRun(value, digest)
      } catch { /* A malformed or unreadable file cannot match. */ }
    }
    if (request !== version.current) return
    setResult(match
      ? 'The local report matches this backup fingerprint. It is unsigned and does not verify a restore or approve cutover.'
      : 'This file is not a matching Quick Rescue dry-run report for this backup.')
  }

  return <details className="min-w-0 max-w-full" aria-label={`Offline Quick Rescue for ${archiveId}.age`}>
    <summary className="cursor-pointer">Plan offline Quick Rescue</summary>
    <div className="flex min-w-0 flex-col gap-2">
      <Text color="subtle">On a trusted Linux recovery machine, use the selected encrypted copy. Set RECOVERY_IDENTITY_FILE to the local key file and NEW_RESCUE_DIRECTORY to a new absolute path under a private directory. Do not share the key.</Text>
      <code className="block whitespace-pre-wrap wrap-anywhere select-text">{command}</code>
      <Text color="subtle">The dry run checks the encrypted bundle and SQLite using private scratch. It does not prepare the destination or start services.</Text>
      <label htmlFor={`offline-rescue-report-${archiveId}`}>Check the dry-run JSON report locally (optional)</label>
      <Input id={`offline-rescue-report-${archiveId}`} type="file" accept=".json,application/json"
        onChange={event => { void check(event.currentTarget.files?.[0]) }} />
      <Text color="subtle">The browser does not upload this file.</Text>
      {result && <Text role="status">{result}</Text>}
    </div>
  </details>
}
