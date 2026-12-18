import { useEffect, useState } from 'react'
import { Input } from './yads/components/Input/Input'
import { Badge } from './yads/components/Badge'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Heading, Text } from './yads/components/Text'
import { focusRing } from './yads/lib/focus'

type Attempt = { stageId: string; status: 'reserved' | 'unconfirmed' | 'sealed'; startedAt: string }
type Pause = { revision: number; paused: boolean }
type Replica = { status: 'verified' | 'unconfirmed'; checkedAt?: string }
type Schedule = { enabled: false } | { enabled: true; time: string; timezone: string; nextUtc?: string; unrecordedSlotUtc?: string; days: string[]; latest?: Attempt; pause?: Pause; canPause: boolean; canEdit: boolean; autoQuarantine: boolean; secondaryVault: boolean; latestReplica?: Replica }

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
    (value.unrecordedSlotUtc !== undefined && (typeof value.unrecordedSlotUtc !== 'string' || !Number.isFinite(Date.parse(value.unrecordedSlotUtc)))) ||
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
  if ((value.canEdit !== undefined && typeof value.canEdit !== 'boolean') || (value.canEdit === true && !pause) ||
      (value.autoQuarantine !== undefined && typeof value.autoQuarantine !== 'boolean') ||
      (value.secondaryVault !== undefined && typeof value.secondaryVault !== 'boolean') ||
      (value.canPause !== undefined && typeof value.canPause !== 'boolean') ||
      (value.canPause === true && !pause) || (pause?.paused && (value.nextUtc !== undefined || value.unrecordedSlotUtc !== undefined))) throw new Error('Invalid schedule control')
  let latest: Attempt | undefined
  if (value.latest !== undefined) {
    const attempt = record(value.latest)
    if (typeof attempt?.stageId !== 'string' || !/^scheduled-pangolin-\d{8}$/.test(attempt.stageId) ||
      typeof attempt.startedAt !== 'string' || !Number.isFinite(Date.parse(attempt.startedAt)) ||
      (attempt.status !== 'reserved' && attempt.status !== 'unconfirmed' && attempt.status !== 'sealed')) throw new Error('Invalid scheduled attempt')
    latest = { stageId: attempt.stageId, status: attempt.status, startedAt: attempt.startedAt }
  }
  let latestReplica: Replica | undefined
  if (value.latestReplica !== undefined) {
    const copy = record(value.latestReplica)
    if (value.secondaryVault !== true || latest?.status !== 'sealed' ||
        (copy?.status !== 'verified' && copy?.status !== 'unconfirmed')) throw new Error('Invalid secondary vault result')
    const stamp = copy.checkedAt
    const checkedAt = typeof stamp === 'string' && Number.isFinite(Date.parse(stamp)) ? stamp : undefined
    if (!checkedAt && (stamp !== undefined || copy.status === 'verified')) throw new Error('Invalid secondary vault time')
    latestReplica = { status: copy.status, checkedAt }
  }
  return { enabled: true, time, timezone, nextUtc: value.nextUtc, unrecordedSlotUtc: value.unrecordedSlotUtc, days, latest, pause, canPause: value.canPause === true, canEdit: value.canEdit === true, autoQuarantine: value.autoQuarantine === true,
    secondaryVault: value.secondaryVault === true, latestReplica }
}

function EditSchedule({ current, onSaved, onStale }: {
  current: Extract<Schedule, { enabled: true }>
  onSaved: (next: Schedule) => void
  onStale: () => void
}) {
  const [open, setOpen] = useState(false)
  const [time, setTime] = useState(current.time)
  const [zone, setZone] = useState(current.timezone)
  const [days, setDays] = useState(current.days)
  const [pending, setPending] = useState(false)
  const [message, setMessage] = useState('')
  async function save(event: React.SubmitEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending || !current.pause) return
    setPending(true)
    setMessage('')
    try {
      const response = await fetch('/api/v1/backup-schedule/cadence', {
        method: 'PUT', credentials: 'same-origin', cache: 'no-store',
        headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
        body: JSON.stringify({ revision: current.pause.revision, atLocal: time, timezone: zone, weekdays: days }),
        signal: AbortSignal.timeout(8_000),
      })
      if (response.status === 412) {
        onStale()
        return
      }
      if (response.status === 400) throw new Error('Use a 24-hour time, a valid IANA time zone, and distinct weekdays.')
      if (!response.ok) throw new Error('Could not confirm the cadence change. Refresh before retrying.')
      onSaved(parseSchedule(await response.json()))
      setOpen(false)
    } catch (err) {
      setMessage(err instanceof Error ? err.message : 'Could not save the cadence.')
    } finally { setPending(false) }
  }

  if (!open) return <div>
    <Button type="button" appearance="secondary" onClick={() => setOpen(true)}>Edit backup cadence</Button>
  </div>
  return <form onSubmit={event => { void save(event) }} className="flex min-w-0 flex-col items-start gap-3">
    <div className="flex flex-wrap items-start gap-3">
      <div className="flex flex-col gap-1">
        <label htmlFor="backup-cadence-time">Local backup time</label>
        <Input id="backup-cadence-time" type="text" placeholder="HH:MM" maxLength={5} pattern="([01][0-9]|2[0-3]):[0-5][0-9]"
          value={time} onChange={e => setTime(e.currentTarget.value)} required disabled={pending} />
      </div>
      <div className="flex min-w-0 flex-col gap-1">
        <label htmlFor="backup-cadence-zone">Time zone</label>
        <Input id="backup-cadence-zone" type="text" value={zone} onChange={e => setZone(e.currentTarget.value)}
          placeholder="Asia/Kolkata" maxLength={64} required disabled={pending} />
      </div>
    </div>
    <fieldset disabled={pending} className="flex flex-wrap gap-x-3 gap-y-1">
      <legend>Weekdays</legend>
      {weekdays.map(day => <label key={day} className="inline-flex items-center gap-1">
        <input type="checkbox" className={focusRing.join(' ')} checked={days.includes(day)} onChange={event => {
          const checked = event.currentTarget.checked
          setDays(previous => weekdays.filter(value => value === day ? checked : previous.includes(value)))
        }} />
        {day}
      </label>)}
    </fieldset>
    <Text color="subtle">Leave all days unchecked to run daily. Saving only affects future slots and does not resume a paused schedule.</Text>
    {message && <Text role="alert">{message}</Text>}
    <div className="flex flex-wrap gap-2">
      <Button type="submit" disabled={pending}>{pending ? 'Saving cadence…' : 'Save backup cadence'}</Button>
      <Button type="button" appearance="secondary" disabled={pending} onClick={() => {
        setTime(current.time); setZone(current.timezone); setDays(current.days); setMessage(''); setOpen(false)
      }}>Cancel</Button>
    </div>
  </form>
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
            {result.secondaryVault && <>
              <Badge>Secondary vault on</Badge>
              {result.latestReplica?.status === 'verified'
                ? <Text>Secondary encrypted copy verified at <time dateTime={result.latestReplica.checkedAt}>
                    {new Date(result.latestReplica.checkedAt ?? '').toLocaleString()}</time>. This is not a restore test.</Text>
                : result.latest?.status === 'sealed'
                  ? <Text>Secondary encrypted copy not confirmed. The primary backup is still sealed.</Text>
                  : <Text>The secondary copy is attempted only after a scheduled backup is sealed.</Text>}
            </>}
            {result.unrecordedSlotUtc && <Text>No attempt recorded for the last closed slot: <time dateTime={result.unrecordedSlotUtc}>
              {new Date(result.unrecordedSlotUtc).toUTCString()}</time>.</Text>}
            <Text color="subtle">Missed windows are not backfilled. Unconfirmed attempts are not retried.</Text>
            {result.autoQuarantine ? <>
              <Badge>Automatic quarantine on</Badge>
              <Text color="subtle">After a successful scheduled backup{result.secondaryVault ? ' with a verified secondary copy' : ''}, the controller can move one verified older copy into quarantine. No files are deleted.</Text>
            </> : <Text color="subtle">Archives are not automatically moved or deleted.</Text>}
          </>}
      </div>
      {result && result !== 'unavailable' && result.enabled && result.canEdit && result.pause &&
        <EditSchedule key={result.pause.revision} current={result} onSaved={next => { setFailure(''); setResult(next) }}
          onStale={() => { setFailure('The schedule changed in another session. Review the current setting before editing again.'); refresh() }} />}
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
