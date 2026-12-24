import { useEffect, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { SelectiveUpdatePreview } from './SelectiveUpdatePreview'
import { ServiceReleaseObservations } from './ServiceReleaseObservations'
import { AutomaticReleaseStatus } from './AutomaticReleaseStatus'
import { Badge } from './yads/components/Badge'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Field } from './yads/components/Field'
import { Input } from './yads/components/Input/Input'
import { Link } from './yads/components/Link'
import { Heading, Text } from './yads/components/Text'
import { apiFetch } from './auth'

type Release = { latest: string; tag: string; status: 'current' | 'update_available' | 'installed_ahead' }
type Result =
  | { state: 'fresh' | 'stale'; report: Release; checkedAt: string }
  | { state: 'unknown' | 'error'; report?: never; checkedAt?: never }

function record(input: unknown): Record<string, unknown> | undefined {
  return typeof input === 'object' && input !== null && !Array.isArray(input) ? input as Record<string, unknown> : undefined
}

function readResult(input: unknown): Result {
  const value = record(input)
  if (value?.state === 'unknown' || value?.state === 'error') return { state: value.state }
  const release = record(value?.report)
  if ((value?.state !== 'fresh' && value?.state !== 'stale') ||
    typeof value.checkedAt !== 'string' || !Number.isFinite(Date.parse(value.checkedAt)) ||
    typeof release?.tag !== 'string' || release.tag.length > 63 ||
    !/^v?\d+\.\d+\.\d+$/.test(release.tag) ||
    release.latest !== release.tag.replace(/^v/, '') ||
    (release.status !== 'current' && release.status !== 'update_available' && release.status !== 'installed_ahead')) {
    throw new Error('Invalid release check result')
  }
  return { state: value.state, checkedAt: value.checkedAt, report: {
    latest: release.latest, tag: release.tag, status: release.status,
  } }
}

export function PangolinUpdate() {
  const [installed, setInstalled] = useState('')
  const [result, setResult] = useState<Result>()
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState('')
  const request = useRef<AbortController | undefined>(undefined)
  useEffect(() => () => request.current?.abort(), [])

  async function check(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy) return
    const controller = new AbortController()
    request.current = controller
    setBusy(true)
    setProblem('')
    setResult(undefined)
    try {
      const response = await apiFetch('/api/v1/pangolin-update-check', {
        method: 'POST', signal: AbortSignal.any([controller.signal, AbortSignal.timeout(8_000)]),
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ installed }),
      })
      if (response.status === 429) {
        setProblem('A check is running or just finished. Wait 15 seconds and retry.')
        return
      }
      if (!response.ok) throw new Error('Release check failed')
      const result = readResult(await response.json())
      if (!controller.signal.aborted) setResult(result)
    } catch {
      if (!controller.signal.aborted) setProblem('Could not reach the controller to check for updates.')
    } finally {
      if (!controller.signal.aborted) setBusy(false)
    }
  }

  const report = result?.report
  const status = report?.status === 'update_available' ? 'Update available'
    : report?.status === 'installed_ahead' ? 'Entered version is newer' : 'Matches latest stable'
  const tag = report?.tag
  return <section aria-labelledby="pangolin-update-heading">
    <Card padding={4} className="gap-4 sm:p-6">
      <Heading level={2} size="lg" id="pangolin-update-heading" tabIndex={-1} className="scroll-mt-4">Pangolin releases</Heading>
      <Text color="subtle">Enter the version running on your VPS. This read-only check compares it with the official stable release; it doesn’t detect your installed version or install an update.</Text>
      <AutomaticReleaseStatus />
      <form onSubmit={check} className="flex flex-wrap items-end gap-3">
        <Field className="max-w-80" label="Installed version (entered by you)">
          <Input id="pangolin-installed-version" placeholder="e.g. 1.28.3" value={installed}
            maxLength={63} autoComplete="off" disabled={busy}
            onChange={event => { setInstalled(event.target.value); setResult(undefined); setProblem('') }} />
        </Field>
        <Button type="submit" disabled={busy}>{busy ? 'Checking…' : 'Check for update'}</Button>
      </form>
      <div role="status" aria-label="Pangolin release check result" className="flex flex-col items-start gap-2 empty:hidden">
        {problem && <Text>{problem}</Text>}
        {result?.state === 'unknown' && <Text>Installed version unknown. Enter an exact stable version such as 1.28.3, not a release channel or pre-release tag.</Text>}
        {result?.state === 'error' && <Text>Could not read the official stable release. No comparison was verified.</Text>}
        {result?.state === 'stale' && <Badge>Stale: latest check failed</Badge>}
        {result?.state === 'fresh' && report && <Badge>{status}</Badge>}
        {report && result?.checkedAt && <>
          <Text>Latest stable release{result.state === 'stale' ? ' at last successful check' : ''}: {report.latest}. Checked <time dateTime={result.checkedAt}>{new Date(result.checkedAt).toLocaleString()}</time>.</Text>
          {tag && <Link href={`https://github.com/fosrl/pangolin/releases/tag/${tag}`}>Read official release notes</Link>}
        </>}
      </div>
      <ServiceReleaseObservations />
      <SelectiveUpdatePreview />
    </Card>
  </section>
}
