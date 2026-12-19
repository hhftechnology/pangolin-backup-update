import { useRef, useState, type FormEvent } from 'react'
import { ApiError, isRecord, requestJson } from './api'
import { ConfirmDialog } from './ConfirmDialog'
import { CopyButton } from './CopyButton'
import { useResource } from './useResource'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Field } from './yads/components/Field/Field'
import { Input } from './yads/components/Input/Input'
import { Text } from './yads/components/Text'
import { Select } from './yads/components/Select'

const presets = {
  standard: 'Standard webhook',
  slack: 'Slack',
  discord: 'Discord',
  ntfy: 'ntfy',
  healthchecks: 'Healthchecks',
} as const
type Preset = keyof typeof presets

// Each format gets a sample address and where to find the real one, so a
// first-time user knows exactly what to paste.
export const receiverExamples: Record<Preset, { url: string; where: string }> = {
  standard: { url: 'https://alerts.example.com/pangolin-backup', where: 'Any HTTPS address that accepts a JSON POST.' },
  slack: { url: 'https://hooks.slack.com/services/T0000/B0000/XXXXXXXX', where: 'In Slack, add an incoming webhook to a channel and copy its webhook URL.' },
  discord: { url: 'https://discord.com/api/webhooks/123456789012345678/your-token', where: 'In Discord, open the channel’s settings, choose Integrations, then Webhooks, create one and choose Copy Webhook URL.' },
  ntfy: { url: 'https://ntfy.sh/your-hard-to-guess-topic', where: 'Use ntfy.sh or your own ntfy server, followed by a topic name that is hard to guess. Subscribe to the same topic in the ntfy app.' },
  healthchecks: { url: 'https://hc-ping.com/your-check-uuid', where: 'In Healthchecks.io, open your check and copy its ping URL.' },
}

// receiverHost names the host in an entered URL, for the IP lookup help.
export function receiverHost(endpoint: string, preset: Preset) {
  try {
    const url = new URL(endpoint.trim())
    if (url.protocol === 'https:' && url.hostname) return url.hostname
  } catch { /* fall back to the example's host */ }
  return new URL(receiverExamples[preset].url).hostname
}

// generateSigningKey makes a 43-character random key from the browser's
// cryptographic random source.
export function generateSigningKey() {
  const bytes = crypto.getRandomValues(new Uint8Array(32))
  return btoa(String.fromCharCode(...bytes)).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

type SavedDraft = { revision: number; addressFamily: 'ipv4' | 'ipv6'; preset: Preset }
type Setup = { mode: 'off' | 'environment'; reviewAvailable: boolean; draftAvailable: boolean; savedDraft?: SavedDraft }

function parseSavedDraft(value: unknown): SavedDraft {
  if (!isRecord(value) || typeof value.revision !== 'number' || !Number.isSafeInteger(value.revision) || value.revision < 1 ||
    (value.addressFamily !== 'ipv4' && value.addressFamily !== 'ipv6') ||
    typeof value.preset !== 'string' || !Object.hasOwn(presets, value.preset) || value.signed !== true) {
    throw new Error('Could not read the stored receiver draft.')
  }
  return { revision: value.revision, addressFamily: value.addressFamily, preset: value.preset as Preset }
}

async function readSetup(signal: AbortSignal): Promise<Setup> {
  const raw = await requestJson('/api/v1/notification-setup', {
    signal, fallbackError: 'Could not read receiver setup capability.',
  })
  if (!isRecord(raw) || (raw.mode !== 'off' && raw.mode !== 'environment') || typeof raw.reviewAvailable !== 'boolean') {
    throw new Error('Could not read receiver setup capability.')
  }
  return {
    mode: raw.mode, reviewAvailable: raw.reviewAvailable, draftAvailable: raw.draftAvailable === true,
    savedDraft: raw.savedDraft === undefined ? undefined : parseSavedDraft(raw.savedDraft),
  }
}

export function useReceiverSetup() {
  return useResource(readSetup)
}

export function NotificationSetupReview({ setup, activeRevision }: {
  setup: ReturnType<typeof useReceiverSetup>
  activeRevision?: number
}) {
  const { data, setData, error, loading, refresh } = setup
  const [endpoint, setEndpoint] = useState('')
  const [pinnedIP, setPinnedIP] = useState('')
  const [preset, setPreset] = useState<Preset>('standard')
  const [result, setResult] = useState<'ipv4' | 'ipv6'>()
  const [problem, setProblem] = useState('')
  const [reviewing, setReviewing] = useState(false)
  const [signingSecret, setSigningSecret] = useState('')
  const [showSecret, setShowSecret] = useState(false)
  const [confirmOpen, setConfirmOpen] = useState(false)
  const [saving, setSaving] = useState(false)
  const [saveBlocked, setSaveBlocked] = useState(false)
  const [saved, setSaved] = useState(false)
  const running = useRef(false)
  const validSecret = signingSecret.length >= 16 && signingSecret.length <= 1024 && !/[^!-~]/.test(signingSecret)

  function clearReview() {
    setResult(undefined)
    setProblem('')
    setSigningSecret('')
    setShowSecret(false)
    setSaved(false)
  }

  async function review(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!data?.reviewAvailable || data.mode !== 'off' || running.current || result) return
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

  async function saveDraft() {
    if (running.current || saveBlocked || !confirmOpen || !result || !validSecret ||
      data?.mode !== 'off' || !data.draftAvailable) return
    running.current = true
    setSaving(true)
    setProblem('')
    try {
      const raw = await requestJson('/api/v1/notification-setup/draft', {
        method: 'PUT',
        body: { revision: data.savedDraft?.revision ?? 0, endpoint: endpoint.trim(), pinnedIP: pinnedIP.trim(), preset, signingSecret },
        fallbackError: 'Could not save the receiver draft.',
      })
      const stored = parseSavedDraft(raw)
      if (stored.revision <= (data.savedDraft?.revision ?? 0) || stored.addressFamily !== result || stored.preset !== preset) {
        throw new Error('Could not confirm the saved receiver draft.')
      }
      setData({ ...data, savedDraft: stored })
      setEndpoint('')
      setPinnedIP('')
      setResult(undefined)
      setSaved(true)
    } catch (err) {
      setResult(undefined)
      setSaveBlocked(true)
      setProblem(err instanceof ApiError && err.status === 409
        ? 'The stored draft or enrollment changed. Reload its status and review your draft again.'
        : 'The controller could not confirm whether the draft was saved. Reload its status before trying again.')
    } finally {
      setSigningSecret('')
      setShowSecret(false)
      setConfirmOpen(false)
      setSaving(false)
      running.current = false
    }
  }

  const example = receiverExamples[preset]
  const host = receiverHost(endpoint, preset)
  if (loading) return <Text color="subtle" role="status">Checking setup options…</Text>
  if (error || !data) return <div className="flex flex-wrap items-center gap-2">
    <Text color="subtle">Receiver setup options are unavailable.</Text>
    <Button type="button" appearance="secondary" onClick={refresh}>Retry setup status</Button>
  </div>
  const storedDraft = data.savedDraft && (
    <div className="flex flex-wrap items-center gap-2">
      <Badge>{activeRevision === data.savedDraft.revision ? 'Draft saved · Active' : 'Draft saved · Not enabled'}</Badge>
      <Text size="sm" color="subtle">
        {presets[data.savedDraft.preset]}, pinned {data.savedDraft.addressFamily === 'ipv4' ? 'IPv4' : 'IPv6'}, signing key stored.
      </Text>
    </div>
  )
  if (data.mode === 'environment') return <div className="flex flex-col gap-2"><Badge>Locked by deployment configuration</Badge>{storedDraft}</div>
  if (!data.reviewAvailable) return <div className="flex flex-col gap-2">{storedDraft}
    <Text color="subtle">Receiver review is not enabled on this controller.</Text>
  </div>

  return <form onSubmit={event => { void review(event) }} className="flex min-w-0 flex-col gap-3">
    {storedDraft}
    {saved && data.savedDraft?.revision !== activeRevision && <Banner type="success" title="Receiver draft saved">Saving a draft does not change delivery or send a test.</Banner>}
    <Text color="subtle">Check the receiver address and format before enrollment. This review does not verify connectivity, save settings, or send anything.</Text>
    <Field label="Receiver format" nativeLabel={false} description="Where your alerts go. Pick Standard webhook for any other HTTPS receiver.">
      <Select value={preset} disabled={reviewing || saving} onValueChange={value => {
        if (typeof value === 'string' && Object.hasOwn(presets, value)) setPreset(value as Preset)
        clearReview()
      }}>
        {Object.entries(presets).map(([value, label]) => <Select.Item key={value} value={value}>{label}</Select.Item>)}
      </Select>
    </Field>
    <Field label="HTTPS receiver URL" description={<>{example.where} It looks like <code className="wrap-anywhere">{example.url}</code></>}>
      <Input type="url" name="endpoint" autoComplete="off" spellCheck={false} required maxLength={2048} placeholder={example.url}
        value={endpoint} disabled={reviewing || saving} onChange={event => { setEndpoint(event.currentTarget.value); clearReview() }} />
    </Field>
    <Field label="Pinned public IP" description={<>The dashboard always connects to this address for {host}, so a changed DNS answer can’t redirect your alerts. To find it, run <code>nslookup {host}</code> on any computer and copy one of the addresses it lists. If the receiver moves to a new address later, alerts stop until you update this.</>}>
      <Input name="pinnedIP" autoComplete="off" spellCheck={false} required maxLength={45} placeholder="203.0.113.25"
        value={pinnedIP} disabled={reviewing || saving} onChange={event => { setPinnedIP(event.currentTarget.value); clearReview() }} />
    </Field>
    {problem && <Banner type="danger" title={saveBlocked ? 'Draft status needs verification' : 'Could not review receiver'}>{problem}</Banner>}
    {saveBlocked && <div><Button type="button" appearance="secondary" onClick={() => {
      clearReview()
      setSaveBlocked(false)
      refresh()
    }}>Reload draft status</Button></div>}
    {result && <Banner type="success" title="Receiver settings passed review">
      {presets[preset]} with a pinned {result === 'ipv4' ? 'IPv4' : 'IPv6'} address. Nothing was saved or sent.
    </Banner>}
    <div><Button type="submit" appearance="secondary" disabled={reviewing || saving || saveBlocked || Boolean(result)}>{reviewing ? 'Reviewing…' : 'Review receiver'}</Button></div>
    {result && !data.draftAvailable && (
      <Text color="subtle">Encrypted draft storage is not available on this controller. No settings can be saved here.</Text>
    )}
    {result && data.draftAvailable && !saveBlocked && (
      <div className="flex min-w-0 flex-col gap-2">
        <Field label="Signing key" description="A secret of 16 or more characters, without spaces, that the dashboard signs each alert with. Choose Generate to make one. Only a standard webhook that checks signatures needs a copy; Slack, Discord, ntfy and Healthchecks ignore it. The key isn’t shown after saving.">
          <Input type={showSecret ? 'text' : 'password'} name="notificationSigningSecret" autoComplete="new-password" spellCheck={false}
            value={signingSecret} disabled={saving} maxLength={1024} onChange={event => { setSigningSecret(event.currentTarget.value); setShowSecret(false) }} />
        </Field>
        <div className="flex flex-wrap items-center gap-2">
          <Button type="button" appearance="secondary" disabled={saving} onClick={() => { setSigningSecret(generateSigningKey()); setShowSecret(true) }}>Generate</Button>
          {showSecret && validSecret && <CopyButton value={signingSecret} label="Copy key" ariaLabel="Copy the signing key" />}
        </div>
        <div><Button type="button" disabled={!validSecret || saving} onClick={() => setConfirmOpen(true)}>Save receiver draft</Button></div>
      </div>
    )}
    <ConfirmDialog open={confirmOpen} title="Save this receiver as a draft?"
      description="The controller stores the address and signing key in the encrypted draft. It will not enable notifications or send a test."
      confirmLabel="Save draft" busy={saving} onOpenChange={setConfirmOpen} onConfirm={() => { void saveDraft() }} />
  </form>
}
