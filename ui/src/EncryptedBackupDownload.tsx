import { useEffect, useRef, useState } from 'react'
import { Button } from './yads/components/Button'
import { Text } from './yads/components/Text'
import { downloadEncryptedBackup, type ArchiveHistoryEntry } from './stage-archive-api'

export function EncryptedBackupDownload({ entry, disabled }: { entry: ArchiveHistoryEntry; disabled: boolean }) {
  const [busy, setBusy] = useState(false)
  const [status, setStatus] = useState('')
  const request = useRef<AbortController | undefined>(undefined)
  useEffect(() => () => request.current?.abort(), [])

  async function download() {
    if (request.current || disabled) return
    const controller = new AbortController()
    request.current = controller
    setBusy(true)
    setStatus('')
    try {
      await downloadEncryptedBackup(entry, controller.signal)
      if (!controller.signal.aborted) setStatus('Fingerprint matched. Encrypted copy sent to browser downloads. Restore not tested.')
    } catch (error) {
      if (!controller.signal.aborted) setStatus(error instanceof Error ? error.message : 'Could not verify the encrypted download.')
    } finally {
      if (!controller.signal.aborted) setBusy(false)
      request.current = undefined
    }
  }

  return <div className="flex min-w-0 flex-col gap-1">
    <Button type="button" appearance="secondary" disabled={disabled || busy}
      aria-label={`Download encrypted copy of ${entry.stageId}.age`}
      onClick={() => { void download() }}>{busy ? 'Verifying encrypted copy…' : 'Download encrypted copy'}</Button>
    {status && <Text role="status">{status}</Text>}
  </div>
}
