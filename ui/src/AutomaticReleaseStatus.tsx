import { useEffect, useState } from 'react'
import { Badge } from './yads/components/Badge'
import { Button } from './yads/components/Button'
import { Link } from './yads/components/Link'
import { Heading, Text } from './yads/components/Text'
import { apiFetch } from './auth'

const stableTag = /^v?(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)$/
const comparisonLabels = {
  current: 'Enrolled version matches latest stable',
  update_available: 'Update available',
  installed_ahead: 'Enrolled version is newer',
} as const
const outcomeLabels = {
  waiting: 'No automatic check recorded for this version',
  pending: 'Last attempt has no confirmed result',
  succeeded: 'Last check succeeded',
  rate_limited: 'Official source rate-limited the last check',
  unavailable: 'Official release data was unavailable',
} as const

type ComparisonKey = keyof typeof comparisonLabels
type OutcomeKey = keyof typeof outcomeLabels
type Status = { enabled: false } | {
  enabled: true; installed: string; outcome: OutcomeKey; lastAttempt?: string; eligibleAt?: string;
  comparison?: { verified: string; stale: boolean; tag: string; status: ComparisonKey };
}

function object(value: unknown): Record<string, unknown> | undefined {
  return value !== null && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : undefined
}
function date(value: unknown): value is string {
  return typeof value === 'string' && Number.isFinite(Date.parse(value))
}
function stringKey<T extends Record<string, string>>(value: unknown, keys: T): value is Extract<keyof T, string> {
  return typeof value === 'string' && Object.hasOwn(keys, value)
}

function parseStatus(input: unknown): Status {
  const value = object(input)
  if (value?.enabled === false) return { enabled: false }
  if (value?.enabled !== true || typeof value.installed !== 'string' || value.installed.length > 62 ||
    !stableTag.test(value.installed) || !stringKey(value.outcome, outcomeLabels) ||
    (value.lastAttempt !== undefined && !date(value.lastAttempt)) ||
    (value.eligibleAt !== undefined && !date(value.eligibleAt))) throw new Error('Invalid release status')
  let comparison: Extract<Status, { enabled: true }>['comparison']
  if (value.comparison !== undefined) {
    const previous = object(value.comparison)
    if (!date(previous?.verified) || typeof previous.stale !== 'boolean' || typeof previous.tag !== 'string' ||
      previous.tag.length > 63 || !stableTag.test(previous.tag) ||
      !stringKey(previous.status, comparisonLabels)) throw new Error('Invalid release comparison')
    comparison = { verified: previous.verified, stale: previous.stale, tag: previous.tag, status: previous.status }
  }
  return { enabled: true, installed: value.installed, outcome: value.outcome,
    lastAttempt: value.lastAttempt, eligibleAt: value.eligibleAt, comparison }
}

function Timestamp({ value }: { value: string }) {
  return <time dateTime={value}>{new Date(value).toLocaleString()}</time>
}

export async function readReleaseStatus(signal: AbortSignal) {
  const response = await apiFetch('/api/v1/pangolin-update-status', { signal: AbortSignal.any([signal, AbortSignal.timeout(8000)]) })
  if (!response.ok) throw new Error('Could not read release status')
  return parseStatus(await response.json())
}

export function AutomaticReleaseStatus({ planned }: { planned?: string }) {
  const [generation, setGeneration] = useState(0)
  const [status, setStatus] = useState<Status | 'unavailable'>()
  useEffect(() => {
    const controller = new AbortController()
    readReleaseStatus(controller.signal).then(result => {
      if (!controller.signal.aborted) setStatus(result)
    }).catch(() => { if (!controller.signal.aborted) setStatus('unavailable') })
    return () => controller.abort()
  }, [generation])

  return <section aria-labelledby="automatic-pangolin-releases" className="flex flex-col gap-2">
    <div className="flex flex-wrap items-center gap-2">
      <Heading level={3} size="base" id="automatic-pangolin-releases">Automatic release checks</Heading>
      <Button type="button" appearance="secondary" disabled={!status}
        onClick={() => { setStatus(undefined); setGeneration(value => value + 1) }}>Refresh release status</Button>
    </div>
    <div role="status" aria-label="Automatic release status" className="flex flex-col items-start gap-2">
      {planned && status && status !== 'unavailable' && <Text>{status.enabled && status.installed.replace(/^v/, '') === planned.replace(/^v/, '')
        ? 'The controller is tracking the requested version.' : 'The controller has not reported the requested version yet.'}</Text>}
      {!status ? <Text>Loading automatic release status…</Text> :
        status === 'unavailable' ? <Text>Could not read automatic release status.</Text> :
        !status.enabled ? <Text color="subtle">Off. An administrator can enroll an installed version for daily checks.</Text> : <>
          <Text>Enrolled version: {status.installed}, entered by an administrator and not detected from your host.</Text>
          <Badge>{outcomeLabels[status.outcome]}</Badge>
          {status.lastAttempt && <Text>Last attempt: <Timestamp value={status.lastAttempt} />.</Text>}
          {status.eligibleAt && <Text>Another automatic check is allowed after <Timestamp value={status.eligibleAt} />.</Text>}
          {status.comparison && <>
            <Badge>{status.comparison.stale ? 'Stale: last verified comparison' : comparisonLabels[status.comparison.status]}</Badge>
            <Text>Stable release at last verification: {status.comparison.tag}. Verified <Timestamp value={status.comparison.verified} />.</Text>
            <Link href={`https://github.com/fosrl/pangolin/releases/tag/${status.comparison.tag}`}>Read checked release notes</Link>
          </>}
        </>}
    </div>
  </section>
}
