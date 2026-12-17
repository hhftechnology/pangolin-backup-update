import { useEffect, useState } from 'react'
import { Badge } from './yads/components/Badge'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Heading, Text } from './yads/components/Text'

type Attempt = { stageId: string; status: 'reserved' | 'unconfirmed' | 'sealed'; startedAt: string }
type Schedule = { enabled: false } | { enabled: true; atUtc: string; nextUtc: string; latest?: Attempt }

function record(input: unknown): Record<string, unknown> | undefined {
  return input !== null && typeof input === 'object' && !Array.isArray(input) ? input as Record<string, unknown> : undefined
}

function parseSchedule(input: unknown): Schedule {
  const value = record(input)
  if (value?.enabled === false) return { enabled: false }
  if (value?.enabled !== true || typeof value.atUtc !== 'string' || !/^(?:[01]\d|2[0-3]):[0-5]\d$/.test(value.atUtc) ||
    typeof value.nextUtc !== 'string' || !Number.isFinite(Date.parse(value.nextUtc))) throw new Error('Invalid backup schedule')
  let latest: Attempt | undefined
  if (value.latest !== undefined) {
    const attempt = record(value.latest)
    if (typeof attempt?.stageId !== 'string' || !/^scheduled-pangolin-\d{8}$/.test(attempt.stageId) ||
      typeof attempt.startedAt !== 'string' || !Number.isFinite(Date.parse(attempt.startedAt)) ||
      (attempt.status !== 'reserved' && attempt.status !== 'unconfirmed' && attempt.status !== 'sealed')) throw new Error('Invalid scheduled attempt')
    latest = { stageId: attempt.stageId, status: attempt.status, startedAt: attempt.startedAt }
  }
  return { enabled: true, atUtc: value.atUtc, nextUtc: value.nextUtc, latest }
}

export function BackupSchedule() {
  const [result, setResult] = useState<Schedule | 'unavailable'>()
  const [request, setRequest] = useState(0)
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
        <Heading level={2} size="lg" id="backup-schedule-heading">Daily backup schedule</Heading>
        <Button type="button" appearance="secondary" disabled={!result} onClick={() => { setResult(undefined); setRequest(value => value + 1) }}>Refresh schedule</Button>
      </div>
      <div role="status" className="flex flex-col items-start gap-2">
        {!result ? <Text>Loading backup schedule…</Text> :
          result === 'unavailable' ? <Text>Could not read the backup schedule.</Text> :
          !result.enabled ? <><Badge>Off</Badge><Text>An administrator can enable daily capture on an enrolled controller.</Text></> : <>
            <Badge>Daily at {result.atUtc} UTC</Badge>
            <Text>Next regular slot: <time dateTime={result.nextUtc}>{new Date(result.nextUtc).toUTCString()}</time>.</Text>
            {!result.latest ? <Text>No scheduled attempt recorded yet.</Text> : <>
              <Text>Latest scheduled attempt: {result.latest.stageId}.age</Text>
              <Badge>{result.latest.status === 'sealed' ? 'Sealed, not restore-tested' : 'Not confirmed'}</Badge>
            </>}
            <Text color="subtle">Missed windows are not backfilled. Unconfirmed attempts are not retried. Archives are not automatically pruned.</Text>
          </>}
      </div>
    </Card>
  </section>
}
