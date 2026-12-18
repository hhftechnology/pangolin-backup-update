import { useRef, useState, type FormEvent } from 'react'
import { isRecord, requestJson } from './api'
import { useResource } from './useResource'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Field } from './yads/components/Field/Field'
import { Input } from './yads/components/Input/Input'
import { Text } from './yads/components/Text'
import { focusRing } from './yads/lib/focus'

const presets = {
  standard: 'Standard webhook',
  slack: 'Slack',
  discord: 'Discord',
  ntfy: 'ntfy',
  healthchecks: 'Healthchecks',
} as const
type Preset = keyof typeof presets

async function readSetup(signal: AbortSignal) {
  const raw = await requestJson('/api/v1/notification-setup', {
    signal, fallbackError: 'Could not read receiver setup capability.',
  })
  if (!isRecord(raw) || (raw.mode !== 'off' && raw.mode !== 'environment') || typeof raw.reviewAvailable !== 'boolean') {
    throw new Error('Could not read receiver setup capability.')
  }
  return { mode: raw.mode, reviewAvailable: raw.reviewAvailable }
}

export function NotificationSetupReview() {
  const { data, error, loading, refresh } = useResource(readSetup)
  const [endpoint, setEndpoint] = useState('')
  const [pinnedIP, setPinnedIP] = useState('')
  const [preset, setPreset] = useState<Preset>('standard')
  const [result, setResult] = useState<'ipv4' | 'ipv6'>()
  const [problem, setProblem] = useState('')
  const [reviewing, setReviewing] = useState(false)
  const running = useRef(false)

  function clearReview() {
    setResult(undefined)
    setProblem('')
  }

  async function review(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!data?.reviewAvailable || data.mode !== 'off' || running.current) return
    running.current = true
    setReviewing(true)
    clearReview()
    try {
      const raw = await requestJson('/api/v1/notification-setup/review', {
        method: 'POST', body: { endpoint: endpoint.trim(), pinnedIP: pinnedIP.trim(), preset },
        fallbackError: 'Could not review receiver settings.',
      })
      if (!isRecord(raw) || raw.state !== 'reviewed' || raw.preset !== preset ||
        (raw.pinnedIPFamily !== 'ipv4' && raw.pinnedIPFamily !== 'ipv6')) {
        throw new Error('The controller could not confirm the review.')
      }
      setResult(raw.pinnedIPFamily)
    } catch (err) {
      setProblem(err instanceof Error ? err.message : 'Could not review receiver settings.')
    } finally {
      running.current = false
      setReviewing(false)
    }
  }

  if (loading) return <Text color="subtle" role="status">Checking setup options…</Text>
  if (error || !data) return <div className="flex flex-wrap items-center gap-2">
    <Text color="subtle">Receiver setup options are unavailable.</Text>
    <Button type="button" appearance="secondary" onClick={refresh}>Retry setup status</Button>
  </div>
  if (data.mode === 'environment') return <div><Badge>Locked by deployment configuration</Badge></div>
  if (!data.reviewAvailable) return <Text color="subtle">Receiver review is not enabled on this controller.</Text>

  return <form onSubmit={event => { void review(event) }} className="flex min-w-0 flex-col gap-3">
    <Text color="subtle">Check the receiver address and format before enrollment. This review does not verify connectivity, save settings, or send anything.</Text>
    <Field label="HTTPS receiver URL" description="Use the exact receiver hostname and path.">
      <Input type="url" name="endpoint" autoComplete="off" spellCheck={false} required maxLength={2048}
        value={endpoint} disabled={reviewing} onChange={event => { setEndpoint(event.currentTarget.value); clearReview() }} />
    </Field>
    <Field label="Pinned public IP" description="Use the receiver’s public IPv4 or IPv6 address.">
      <Input name="pinnedIP" autoComplete="off" spellCheck={false} required maxLength={45}
        value={pinnedIP} disabled={reviewing} onChange={event => { setPinnedIP(event.currentTarget.value); clearReview() }} />
    </Field>
    <label className="flex min-w-0 flex-col gap-1">
      Receiver format
      <select value={preset} disabled={reviewing} className={'min-h-10 rounded-input border border-input-border bg-input-background px-2 ' + focusRing.join(' ')}
        onChange={event => {
          const value = event.currentTarget.value
          if (Object.hasOwn(presets, value)) setPreset(value as Preset)
          clearReview()
        }}>
        {Object.entries(presets).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
      </select>
    </label>
    {problem && <Banner type="danger" title="Could not review receiver">{problem}</Banner>}
    {result && <Banner type="success" title="Receiver settings passed review">
      {presets[preset]} with a pinned {result === 'ipv4' ? 'IPv4' : 'IPv6'} address. Nothing was saved or sent.
    </Banner>}
    <div><Button type="submit" appearance="secondary" disabled={reviewing}>{reviewing ? 'Reviewing…' : 'Review receiver'}</Button></div>
  </form>
}
