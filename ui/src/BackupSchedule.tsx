import { useEffect, useState } from 'react'
import { isRecord, requestJson } from './api'
import { formatDateTime, formatDateTimeInZone, formatElapsedSince } from './format'
import { Input } from './yads/components/Input/Input'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Checkbox } from './yads/components/Checkbox'
import { Field } from './yads/components/Field/Field'
import { Skeleton } from './yads/components/Skeleton'
import { Heading, Text } from './yads/components/Text'
import { apiFetch } from './auth'

type Attempt = { stageId: string; status: 'reserved' | 'unconfirmed' | 'sealed'; startedAt: string }
type Pause = { revision: number; paused: boolean }
type Replica = { status: 'verified' | 'unconfirmed'; checkedAt?: string }
type Schedule = { enabled: false } | {
  enabled: true
  time: string
  timezone: string
  nextUtc?: string
  unrecordedSlotUtc?: string
  days: string[]
  latest?: Attempt
  pause?: Pause
  canPause: boolean
  canEdit: boolean
  autoQuarantine: boolean
  secondaryVault: boolean
  latestReplica?: Replica
  lastSkipReason?: string
  freshnessHours?: number
  stale?: boolean
}

const weekdays = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']

const skipReasonText: Record<string, string> = {
  paused: 'Scheduled run skipped because the schedule is paused.',
  locked: 'Scheduled run skipped because another backup held the lock.',
  disk_low: 'Scheduled run skipped because controller vault disk space is below the safety threshold.',
  clock_future: 'Scheduled run skipped because a future-dated entry was clamped until the clock catches up.',
  backoff: 'Retry deferred during bounded backoff.',
}

function parseSchedule(input: unknown): Schedule {
  if (!isRecord(input)) throw new Error('Invalid backup schedule')
  const value = input
  if (value.enabled === false) return { enabled: false }
  if (value.enabled !== true) throw new Error('Invalid backup schedule')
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
    const control = isRecord(value.pause) ? value.pause : undefined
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
    const attempt = isRecord(value.latest) ? value.latest : undefined
    if (typeof attempt?.stageId !== 'string' || !/^scheduled-pangolin-\d{8}(?:-r\d+)?$/.test(attempt.stageId) ||
      typeof attempt.startedAt !== 'string' || !Number.isFinite(Date.parse(attempt.startedAt)) ||
      (attempt.status !== 'reserved' && attempt.status !== 'unconfirmed' && attempt.status !== 'sealed')) throw new Error('Invalid scheduled attempt')
    latest = { stageId: attempt.stageId, status: attempt.status, startedAt: attempt.startedAt }
  }
  let latestReplica: Replica | undefined
  if (value.latestReplica !== undefined) {
    const copy = isRecord(value.latestReplica) ? value.latestReplica : undefined
    if (value.secondaryVault !== true || latest?.status !== 'sealed' ||
        (copy?.status !== 'verified' && copy?.status !== 'unconfirmed')) throw new Error('Invalid secondary vault result')
    const stamp = copy.checkedAt
    const checkedAt = typeof stamp === 'string' && Number.isFinite(Date.parse(stamp)) ? stamp : undefined
    if (!checkedAt && (stamp !== undefined || copy.status === 'verified')) throw new Error('Invalid secondary vault time')
    latestReplica = { status: copy.status, checkedAt }
  }
  return {
    enabled: true,
    time,
    timezone,
    nextUtc: value.nextUtc,
    unrecordedSlotUtc: value.unrecordedSlotUtc,
    days,
    latest,
    pause,
    canPause: value.canPause === true,
    canEdit: value.canEdit === true,
    autoQuarantine: value.autoQuarantine === true,
    secondaryVault: value.secondaryVault === true,
    latestReplica,
    lastSkipReason: typeof value.lastSkipReason === 'string' ? value.lastSkipReason : undefined,
    freshnessHours: typeof value.freshnessHours === 'number' && Number.isFinite(value.freshnessHours) ? value.freshnessHours : undefined,
    stale: typeof value.stale === 'boolean' ? value.stale : undefined,
  }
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
      const response = await apiFetch('/api/v1/backup-schedule/cadence', {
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
  return <form onSubmit={event => { void save(event) }} className="flex min-w-0 flex-col gap-3">
    <div className="grid gap-3 sm:grid-cols-2">
      <Field label="Local backup time" disabled={pending} className="min-w-0">
        <Input id="backup-cadence-time" type="text" placeholder="HH:MM" maxLength={5} pattern="([01][0-9]|2[0-3]):[0-5][0-9]"
          value={time} onChange={e => setTime(e.currentTarget.value)} required disabled={pending} />
      </Field>
      <Field label="Time zone" disabled={pending} className="min-w-0">
        <Input id="backup-cadence-zone" type="text" value={zone} onChange={e => setZone(e.currentTarget.value)}
          placeholder="Asia/Kolkata" maxLength={64} required disabled={pending} />
      </Field>
    </div>
    <fieldset disabled={pending} className="min-w-0">
      <legend><Text render={<span />} weight="semibold">Weekdays</Text></legend>
      <Text size="sm" color="subtle">Leave all days unchecked to run daily.</Text>
      <div className="grid gap-x-3 gap-y-2 pt-2 min-[375px]:grid-cols-2 sm:grid-cols-3 lg:grid-cols-4">
        {weekdays.map(day => <Checkbox key={day} className="pointer-coarse:min-h-11" label={day}
          checked={days.includes(day)} disabled={pending} onCheckedChange={checked => {
            setDays(previous => weekdays.filter(value => value === day ? checked : previous.includes(value)))
          }} />)}
      </div>
    </fieldset>
    <Text color="subtle">Saving only affects future slots and does not resume a paused schedule.</Text>
    {message && <Text role="alert">{message}</Text>}
    <div className="flex flex-wrap gap-2">
      <Button type="submit" disabled={pending}>{pending ? 'Saving cadence…' : 'Save backup cadence'}</Button>
      <Button type="button" appearance="secondary" disabled={pending} onClick={() => {
        setTime(current.time); setZone(current.timezone); setDays(current.days); setMessage(''); setOpen(false)
      }}>Cancel</Button>
    </div>
  </form>
}

export function BackupSchedule({ readOnly = false }: { readOnly?: boolean }) {
  const [result, setResult] = useState<Schedule | 'unavailable'>()
  const [request, setRequest] = useState(0)
  const [refreshing, setRefreshing] = useState(false)
  const [saving, setSaving] = useState(false)
  const [failure, setFailure] = useState('')
  const [now, setNow] = useState(Date.now)
  function refresh() {
    setRefreshing(true)
    setRequest(value => value + 1)
  }
  async function setPaused(control: Pause) {
    setSaving(true)
    setFailure('')
    try {
      await requestJson('/api/v1/backup-schedule/pause', {
        method: 'PUT',
        body: { revision: control.revision, paused: !control.paused },
        fallbackError: 'Could not confirm the schedule change. The current setting is shown below.',
      })
    } catch (err) {
      if (err instanceof Error && 'status' in err && err.status === 412) {
        setFailure('The schedule changed in another session. Review the current setting before trying again.')
      } else {
        setFailure('Could not confirm the schedule change. The current setting is shown below.')
      }
    } finally {
      setSaving(false)
      refresh()
    }
  }
  useEffect(() => {
    const controller = new AbortController()
    const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(8_000)])
    apiFetch('/api/v1/backup-schedule', { signal }).then(async response => {
      if (!response.ok) throw new Error('Cannot read backup schedule')
      const schedule = parseSchedule(await response.json())
      if (!controller.signal.aborted) setResult(schedule)
    }).catch(() => {
      if (!controller.signal.aborted) setResult('unavailable')
    }).finally(() => {
      if (!controller.signal.aborted) setRefreshing(false)
    })
    return () => controller.abort()
  }, [request])

  const running = Boolean(result && result !== 'unavailable' && result.enabled && result.latest?.status === 'reserved')
  useEffect(() => {
    if (!running) return
    const tick = window.setInterval(() => {
      setNow(Date.now())
      if (document.visibilityState === 'visible') {
        setRequest(value => value + 1)
      }
    }, 3000)
    return () => window.clearInterval(tick)
  }, [running])

  return <section aria-labelledby="backup-schedule-heading">
    <Card padding={4} className="gap-3 sm:p-6">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <Heading level={2} size="lg" id="backup-schedule-heading" tabIndex={-1} className="scroll-mt-4">Backup schedule</Heading>
        <Button type="button" appearance="secondary" disabled={!result || saving || refreshing} onClick={() => { setFailure(''); refresh() }}>
          {refreshing ? 'Refreshing…' : 'Refresh schedule'}
        </Button>
      </div>
      {failure && <Text role="alert">{failure}</Text>}
      <div role="status" aria-busy={refreshing} className="flex flex-col items-start gap-2 wrap-anywhere">
        {!result ? <><span className="sr-only">Loading backup schedule…</span><Skeleton className="h-6 w-48 max-w-full" /></> :
          result === 'unavailable' ? <Text>Could not read the backup schedule.</Text> :
          !result.enabled ? <><Badge>Off</Badge><Text>An administrator can enable scheduled capture on an enrolled controller.</Text></> : <>
            <Text weight="semibold">{result.days.length ? `Weekly on ${result.days.join(', ')}` : 'Daily'} at {result.time} {result.timezone}</Text>
            {result.stale && (
              <Banner type="warning" title="Scheduled backups are stale">
                {result.freshnessHours !== undefined
                  ? `No sealed backup completed within the ${result.freshnessHours}-hour freshness window.`
                  : 'No recent sealed backup is within the configured freshness window.'}
              </Banner>
            )}
            {result.pause?.paused ? <><Badge>Paused</Badge><Text>Scheduled capture is paused. Manual backups are still available.</Text></> : result.nextUtc ? (
              <Text>
                Next regular slot:{' '}
                <time dateTime={result.nextUtc}>{formatDateTimeInZone(result.nextUtc, result.timezone)}</time>{' '}
                ({new Date(result.nextUtc).toUTCString()}).
              </Text>
            ) : <Text>Next regular slot is not available.</Text>}
            {result.lastSkipReason && (
              <Text color="subtle">
                {skipReasonText[result.lastSkipReason] ?? `Last skipped run: ${result.lastSkipReason}.`}
              </Text>
            )}
            {!result.latest ? <Text>No scheduled attempt recorded yet.</Text> : <>
              <Text>Latest scheduled attempt: {result.latest.stageId}.age</Text>
              <div className="flex flex-wrap items-center gap-2">
                <Badge>{result.latest.status === 'sealed' ? 'Sealed, not restore-tested' : 'Not confirmed'}</Badge>
                {result.latest.status === 'reserved' && (
                  <Text color="subtle">Running (started {formatElapsedSince(result.latest.startedAt, now)})</Text>
                )}
              </div>
            </>}
            {result.secondaryVault && <>
              <Badge>Secondary vault on</Badge>
              {result.latestReplica?.status === 'verified'
                ? <Text>Secondary encrypted copy verified at <time dateTime={result.latestReplica.checkedAt}>
                    {formatDateTime(result.latestReplica.checkedAt ?? '')}</time>. This is not a restore test.</Text>
                : result.latest?.status === 'sealed'
                  ? <Text>Secondary encrypted copy not confirmed. The primary backup is still sealed.</Text>
                  : <Text>The secondary copy is attempted only after a scheduled backup is sealed.</Text>}
            </>}
            {result.unrecordedSlotUtc && <Text>No attempt recorded for the last closed slot: <time dateTime={result.unrecordedSlotUtc}>
              {formatDateTimeInZone(result.unrecordedSlotUtc, result.timezone)}</time>.</Text>}
            <Text color="subtle">Missed windows are not backfilled automatically. Interrupted attempts retry within bounded backoff.</Text>
            {result.autoQuarantine ? <>
              <Badge>Automatic quarantine on</Badge>
              <Text color="subtle">After a successful scheduled backup{result.secondaryVault ? ' with a verified secondary copy' : ''}, the controller can move one verified older copy into quarantine. No files are deleted.</Text>
            </> : <Text color="subtle">Archives are not automatically moved or deleted.</Text>}
          </>}
      </div>
      {!readOnly && !refreshing && result && result !== 'unavailable' && result.enabled && result.canEdit && result.pause &&
        <EditSchedule key={result.pause.revision} current={result} onSaved={next => { setFailure(''); setResult(next) }}
          onStale={() => { setFailure('The schedule changed in another session. Review the current setting before editing again.'); refresh() }} />}
      {!readOnly && !refreshing && result && result !== 'unavailable' && result.enabled && result.canPause && result.pause &&
        <div className="flex flex-col items-start gap-2">
          <Button type="button" appearance="secondary" disabled={saving} onClick={() => { if (result.pause) void setPaused(result.pause) }}>
            {saving ? 'Saving…' : result.pause.paused ? 'Resume scheduled backups' : 'Pause scheduled backups'}
          </Button>
          <Text color="subtle">Pausing doesn’t stop a backup already running. Resuming starts with the next regular slot.</Text>
        </div>}
    </Card>
  </section>
}
