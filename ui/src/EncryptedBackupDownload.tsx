import { useEffect, useRef, useState } from 'react'
import { Button } from './yads/components/Button'
import { Text } from './yads/components/Text'
import { formatBytes } from './format'
import { downloadEncryptedBackup, type ArchiveHistoryEntry, type DownloadProgress } from './stage-archive-api'

export function EncryptedBackupDownload({ entry, disabled }: { entry: ArchiveHistoryEntry; disabled: boolean }) {
  const [busy, setBusy] = useState(false)
  const [status, setStatus] = useState('')
  const [progress, setProgress] = useState<DownloadProgress>()
  const request = useRef<AbortController | undefined>(undefined)
  useEffect(() => () => request.current?.abort(), [])

  async function download() {
    if (request.current || disabled) return
    const controller = new AbortController()
    request.current = controller
    setBusy(true)
    setStatus('')
    setProgress(undefined)
    try {
      await downloadEncryptedBackup(entry, controller.signal, next => {
        if (!controller.signal.aborted) setProgress(next)
      })
      if (!controller.signal.aborted) setStatus('Fingerprint matched. Encrypted copy sent to browser downloads. Restore not tested.')
    } catch (error) {
      if (!controller.signal.aborted) setStatus(error instanceof Error ? error.message : 'Could not verify the encrypted download.')
    } finally {
      if (request.current === controller) {
        request.current = undefined
        if (!controller.signal.aborted) {
          setBusy(false)
          setProgress(undefined)
        }
      }
    }
  }

  function cancel() {
    request.current?.abort()
    request.current = undefined
    setBusy(false)
    setProgress(undefined)
    setStatus('Download cancelled.')
  }

  const pct = progress && progress.totalBytes > 0
    ? Math.min(100, Math.round((progress.receivedBytes / progress.totalBytes) * 100))
    : undefined

  return <div className="flex min-w-0 flex-col gap-1">
    <div className="flex flex-wrap gap-2">
      <Button
        type="button"
        appearance="secondary"
        disabled={disabled || busy}
        aria-label={`Download encrypted copy of ${entry.stageId}.age`}
        onClick={() => { void download() }}
      >
        {busy ? (pct !== undefined ? `Downloading ${pct}%…` : 'Verifying encrypted copy…') : 'Download encrypted copy'}
      </Button>
      {busy && <Button type="button" appearance="secondary" onClick={cancel}>Cancel download</Button>}
    </div>
    {busy && progress && (
      <Text role="status" color="subtle" size="sm">
        Received {formatBytes(progress.receivedBytes)} of {formatBytes(progress.totalBytes)} ({pct ?? 0}%).
      </Text>
    )}
    {status && <Text role="status">{status}</Text>}
  </div>
}
