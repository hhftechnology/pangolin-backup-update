import { useEffect, useState } from 'react'
import { Badge } from './yads/components/Badge'
import { Button } from './yads/components/Button'
import { Heading, Text } from './yads/components/Text'
import { apiFetch } from './auth'

const labels = {
  current: 'Tag matches latest stable',
  update_available: 'Update available',
  installed_ahead: 'Tag is newer than latest stable',
  rate_limited: 'Release source rate-limited the check',
  release_unavailable: 'Official release unavailable',
  unknown_version_tag: 'No exact stable tag',
  unsupported_image: 'Image is not on the supported list',
  not_running: 'Container is not running',
  observation_unavailable: 'Container could not be observed',
} as const

const pinLabels = {
  matched: 'Configured digest matches local image metadata',
  not_pinned: 'Only a tag was configured',
  not_confirmed: 'Configured digest not confirmed locally',
  unavailable: 'Local image metadata unavailable',
  observation_changed: 'The container changed during the check',
} as const

type Row = {
  name: string; status: keyof typeof labels; component?: string; configuredTag?: string; stableTag?: string;
  localPinState?: keyof typeof pinLabels; localPinDigest?: string;
}
type Observation = { state: 'loading' | 'off' | 'waiting' | 'unavailable' } |
  { state: 'stale'; observedAt: string } | { state: 'fresh'; observedAt: string; services: Row[] }

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}
function isRow(value: unknown): value is Row {
  return isRecord(value) && typeof value.name === 'string' && /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,126}$/.test(value.name) &&
    typeof value.status === 'string' && Object.hasOwn(labels, value.status) &&
    (value.component === undefined || typeof value.component === 'string' && value.component.length <= 12) &&
    (value.localPinState === undefined || typeof value.localPinState === 'string' && Object.hasOwn(pinLabels, value.localPinState)) &&
    (value.localPinState === 'matched' ? typeof value.localPinDigest === 'string' && /^sha256:[a-f0-9]{64}$/.test(value.localPinDigest) :
      value.localPinDigest === undefined) &&
    [value.configuredTag, value.stableTag].every(tag => tag === undefined ||
      typeof tag === 'string' && tag.length <= 63 && /^v?\d+\.\d+\.\d+$/.test(tag))
}
function parseObservation(value: unknown): Observation {
  if (!isRecord(value)) return { state: 'unavailable' }
  const { state, observedAt, services } = value
  if (state === 'off' || state === 'waiting' || state === 'unavailable') return { state }
  if (typeof observedAt !== 'string' || !Number.isFinite(Date.parse(observedAt))) return { state: 'unavailable' }
  if (state === 'stale') return { state, observedAt }
  if (state === 'fresh' && Array.isArray(services) && services.length >= 1 && services.length <= 12 && services.every(isRow)) {
    return { state, observedAt, services }
  }
  return { state: 'unavailable' }
}

export function ServiceReleaseObservations() {
  const [generation, setGeneration] = useState(0)
  const [observation, setObservation] = useState<Observation>({ state: 'loading' })
  useEffect(() => {
    const controller = new AbortController()
    async function read() {
      try {
        const response = await apiFetch('/api/v1/service-release-observations', {
          signal: AbortSignal.any([controller.signal, AbortSignal.timeout(8_000)]),
        })
        const result: unknown = response.ok ? await response.json() : undefined
        if (!controller.signal.aborted) setObservation(parseObservation(result))
      } catch {
        if (!controller.signal.aborted) setObservation({ state: 'unavailable' })
      }
    }
    void read()
    const refresh = window.setInterval(() => void read(), 60_000)
    return () => { controller.abort(); window.clearInterval(refresh) }
  }, [generation])

  return <section aria-labelledby="service-release-observations" className="flex flex-col gap-2">
    <div className="flex flex-wrap items-center gap-2">
      <Heading level={3} size="base" id="service-release-observations" tabIndex={-1} className="scroll-mt-4">Enrolled services</Heading>
      <Button type="button" appearance="secondary" disabled={observation.state === 'loading'}
        onClick={() => { setObservation({ state: 'loading' }); setGeneration(value => value + 1) }}>Refresh observed services</Button>
    </div>
    <Text color="subtle">Configured image tags are not verified running versions. This view cannot install updates.</Text>
    <div role="status" aria-label="Enrolled service release observations" className="flex flex-col gap-2">
      {observation.state === 'loading' && <Text>Loading observed services…</Text>}
      {observation.state === 'off' && <Text>Off. An administrator can enable host-side release observations.</Text>}
      {observation.state === 'waiting' && <Text>Waiting for the first host observation.</Text>}
      {observation.state === 'unavailable' && <Text>Host observations are unavailable. No comparisons are shown.</Text>}
      {(observation.state === 'stale' || observation.state === 'fresh') &&
        <Text>{observation.state === 'stale' ? 'Observation expired. No comparisons are shown. Last observation: ' : 'Observed: '}
          <time dateTime={observation.observedAt}>{new Date(observation.observedAt).toLocaleString()}</time>.</Text>}
      {observation.state === 'fresh' && <ul className="flex flex-col gap-3">
        {observation.services.map(service => <li key={service.name} className="flex flex-wrap items-baseline gap-2 break-all">
          <Text>{service.component ? `${service.component} (${service.name})` : service.name}</Text>
          {service.configuredTag && <Text color="subtle">Configured tag: {service.configuredTag}</Text>}
          {service.stableTag && <Text color="subtle">Latest stable: {service.stableTag}</Text>}
          <Badge>{labels[service.status]}</Badge>
          {service.localPinState && <Text>{pinLabels[service.localPinState]}.</Text>}
          {service.localPinDigest && <details className="min-w-0">
            <summary className="cursor-pointer">Locally observed digest</summary>
            <code className="block wrap-anywhere">{service.localPinDigest}</code>
          </details>}
        </li>)}
      </ul>}
    </div>
  </section>
}
