import { useEffect, useState } from 'react'
import { Badge } from './yads/components/Badge'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Heading, Text } from './yads/components/Text'

type Attempt = { stageId: string; status: 'reserved' | 'unconfirmed' | 'sealed'; startedAt: string }
type Pause = { revision: number; paused: boolean }
type Schedule = { enabled: false } | { enabled: true; time: string; timezone: string; nextUtc?: string; days: string[]; latest?: Attempt; pause?: Pause; canPause: boolean; autoQuarantine: boolean }

const weekdays = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']

function record(input: unknown): Record<string, unknown> | undefined {
  return input !== null && typeof input === 'object' && !Array.isArray(input) ? input as Record<string, unknown> : undefined
}

function parseSchedule(input: unknown): Schedule {
  const value = record(input)
  if (value?.enabled === false) return { enabled: false }
  if (value?.enabled !== true) throw new Error('Invalid backup schedule')
  const time = value.atLocal ?? value.atUtc
  const timezone = value.timezone ?? (value.atLocal === undefined ? 'UTC' : undefined)
  if (typeof time !== 'string' || !/^(?:[01]\d|2[0-3]):[0-5]\d$/.test(time) ||
    typeof timezone !== 'string' || !/^[A-Za-z0-9_+/-]{1,64}$/.test(timezone) ||
    (value.nextUtc !== undefined && (typeof value.nextUtc !== 'string' || !Number.isFinite(Date.parse(value.nextUtc)))) ||
    (value.weekday !== undefined && (typeof value.weekday !== 'string' || !weekdays.includes(value.weekday)))) {
    throw new Error('Invalid backup schedule')
  }
  let days: string[] = typeof value.weekday === 'string' ? [value.weekday] : []
  if (value.weekdays !== undefined) {
    const rawDays: unknown = value.weekdays
    if (days.length !== 0 || !Array.isArray(rawDays) || rawDays.length < 2 || rawDays.length > weekdays.length ||
        !rawDays.every((day): day is string => typeof day === 'string' && weekdays.includes(day)) ||
        new Set(rawDays).size !== rawDays.length) throw new Error('Invalid scheduled days')
    days = rawDays
  }
  let pause: Pause | undefined
  if (value.pause !== undefined) {
    const control = record(value.pause)
    if (typeof control?.revision !== 'number' || !Number.isSafeInteger(control.revision) || control.revision < 0 ||
      typeof control.paused !== 'boolean') throw new Error('Invalid pause state')
    pause = { revision: control.revision, paused: control.paused }
  }
  if ((value.autoQuarantine !== undefined && typeof value.autoQuarantine !== 'boolean') ||
      (value.canPause !== undefined && typeof value.canPause !== 'boolean') ||
      (value.canPause === true && !pause) || (pause?.paused && value.nextUtc !== undefined)) throw new Error('Invalid schedule control')
  let latest: Attempt | undefined
  if (value.latest !== undefined) {
    const attempt = record(value.latest)
    if (typeof attempt?.stageId !== 'string' || !/^scheduled-pangolin-\d{8}$/.test(attempt.stageId) ||
      typeof attempt.startedAt !== 'string' || !Number.isFinite(Date.parse(attempt.startedAt)) ||
      (attempt.status !== 'reserved' && attempt.status !== 'unconfirmed' && attempt.status !== 'sealed')) throw new Error('Invalid scheduled attempt')
    latest = { stageId: attempt.stageId, status: attempt.status, startedAt: attempt.startedAt }
  }
  return { enabled: true, time, timezone, nextUtc: value.nextUtc, days, latest, pause, canPause: value.canPause === true, autoQuarantine: value.autoQuarantine === true }
}

export function BackupSchedule() {
  const [result, setResult] = useState<Schedule | 'unavailable'>()
  const [request, setRequest] = useState(0)
  const [saving, setSaving] = useState(false)
  const [failure, setFailure] = useState('')
  function refresh() {
    setResult(undefined)
    setRequest(value => value + 1)
  }
  async function setPaused(control: Pause) {
    setSaving(true)
    setFailure('')
    try {
      const response = await fetch('/api/v1/backup-schedule/pause', {
        method: 'PUT', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ revision: control.revision, paused: !control.paused }),
        signal: AbortSignal.timeout(8_000),
      })
      if (response.status === 412) {
        setFailure('The schedule changed in another session. Review the current setting before trying again.')
      } else if (!response.ok) {
        setFailure('Could not confirm the schedule change. The current setting is shown below.')
      }
    } catch {
      setFailure('Could not confirm the schedule change. The current setting is shown below.')
    } finally {
      setSaving(false)
      refresh()
    }
  }
  useEffect(() => {
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(8_000)])
    fetch('/api/v1/backup-schedule', { signal }).then(async response => {
      if (!response.ok) throw new Error('Cannot read backup schedule')
      const schedule = parseSchedule(await response.json())
      if (!controller.signal.aborted) setResult(schedule)
    }).catch(() => {
      if (!controller.signal.aborted) setResult('unavailable')
    })
    return () => controller.abort()
  }, [request])
  return <section aria-labelledby="backup-schedule-heading">
    <Card padding={4} className="max-w-240 gap-3 sm:p-6">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <Heading level={2} size="lg" id="backup-schedule-heading">Backup schedule</Heading>
        <Button type="button" appearance="secondary" disabled={!result || saving} onClick={() => { setFailure(''); refresh() }}>Refresh schedule</Button>
      </div>
      {failure && <Text role="alert">{failure}</Text>}
      <div role="status" className="flex flex-col items-start gap-2">
        {!result ? <Text>Loading backup schedule…</Text> :
          result === 'unavailable' ? <Text>Could not read the backup schedule.</Text> :
          !result.enabled ? <><Badge>Off</Badge><Text>An administrator can enable scheduled capture on an enrolled controller.</Text></> : <>
            <Badge>{result.days.length ? `Weekly on ${result.days.join(', ')}` : 'Daily'} at {result.time} {result.timezone}</Badge>
            {result.pause?.paused ? <><Badge>Paused</Badge><Text>Scheduled capture is paused. Manual backups are still available.</Text></> : result.nextUtc ? <Text>Next regular slot: <time dateTime={result.nextUtc}>{new Date(result.nextUtc).toUTCString()}</time>.</Text>
              : <Text>Next regular slot is not available.</Text>}
            {!result.latest ? <Text>No scheduled attempt recorded yet.</Text> : <>
              <Text>Latest scheduled attempt: {result.latest.stageId}.age</Text>
              <Badge>{result.latest.status === 'sealed' ? 'Sealed, not restore-tested' : 'Not confirmed'}</Badge>
            </>}
            <Text color="subtle">Missed windows are not backfilled. Unconfirmed attempts are not retried.</Text>
            {result.autoQuarantine ? <>
              <Badge>Automatic quarantine on</Badge>
              <Text color="subtle">After a successful scheduled backup, the controller can move one verified older copy into quarantine. No files are deleted.</Text>
            </> : <Text color="subtle">Archives are not automatically moved or deleted.</Text>}
          </>}
      </div>
      {result && result !== 'unavailable' && result.enabled && result.canPause && result.pause &&
        <div className="flex flex-col items-start gap-2">
          <Button type="button" appearance="secondary" disabled={saving} onClick={() => { if (result.pause) void setPaused(result.pause) }}>
            {saving ? 'Saving…' : result.pause.paused ? 'Resume scheduled backups' : 'Pause scheduled backups'}
          </Button>
          <Text color="subtle">Pausing doesn’t stop a backup already running. Resuming starts with the next regular slot.</Text>
        </div>}
    </Card>
  </section>
}
