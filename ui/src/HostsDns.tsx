import { useEffect, useId, useRef, useState, type FormEvent, type MouseEvent, type ReactNode } from 'react'
import { Download, Plus, RefreshCw } from 'lucide-react'
import { CopyButton } from './CopyButton'
import { ConfirmDialog } from './ConfirmDialog'
import { formatDateTime } from './format'
import { readHostChecks, validStackPath, type HostCheck } from './host-checks'
import { HostPrerequisites } from './HostPrerequisites'
import { useManaged } from './managed'
import { useResource } from './useResource'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Field } from './yads/components/Field/Field'
import { Input } from './yads/components/Input/Input'
import { SegmentedControl } from './yads/components/SegmentedControl'
import { Select } from './yads/components/Select'
import { Skeleton } from './yads/components/Skeleton'
import { Link } from './yads/components/Link'
import { Heading, Text } from './yads/components/Text'
import {
  InventoryError, addressProblem, exactDomain, exportInventoryJson, literalAddress, observationRecent, observeDNS, observeHost, observeProvider, readInventory, removeInventory, storeDomain, storeHost, usesMountedKey,
  type DNSObservation, type Domain, type DomainValues, type Host, type HostPreflight, type HostRole, type HostValues, type Inventory, type PersistedObservation, type Provider, type ProviderObservation, type RecordType,
} from './hosts-dns-api'

const roleItems: { value: HostRole; label: string }[] = [
  { value: 'source', label: 'Source' }, { value: 'destination', label: 'Destination' }, { value: 'either', label: 'Either' },
]
const providerItems: { value: Provider; label: string }[] = [
  { value: 'cloudflare', label: 'Cloudflare' }, { value: 'porkbun', label: 'Porkbun' }, { value: 'manual', label: 'Manual' },
]
const roleLabel = (role: HostRole) => roleItems.find(item => item.value === role)?.label ?? role
const providerLabel = (provider: Provider) => providerItems.find(item => item.value === provider)?.label ?? provider

type Editor = { kind: 'host'; record?: Host } | { kind: 'domain'; record?: Domain } |
  { kind: 'remove'; resource: 'hosts' | 'domains'; id: number; revision?: number; label: string }

function Choices<T extends string>({ label, options, value, onChange, disabled }: {
  label: string; options: { value: T; label: string }[]; value: T;
  onChange: (value: T) => void; disabled: boolean;
}) {
  return <Field label={label} nativeLabel={false}>
    <SegmentedControl
      aria-label={label} value={value} disabled={disabled} className="max-w-full self-start"
      onValueChange={next => {
        const selected = options.find(option => option.value === next)
        if (selected) onChange(selected.value)
      }}
    >
      {options.map(option => <SegmentedControl.Item
        key={option.value} aria-label={option.label} value={option.value} className="max-sm:px-1.5 max-sm:text-sm"
      >{option.label}</SegmentedControl.Item>)}
    </SegmentedControl>
  </Field>
}

function Summary({ rows }: { rows: readonly (readonly [string, string])[] }) {
  return <dl className="grid gap-3 sm:grid-cols-2">
    {rows.map(([label, value]) => <div key={label} className="min-w-0">
      <dt><Text weight="semibold" render={<span />}>{label}</Text></dt>
      <dd className="wrap-anywhere">{value}</dd>
    </div>)}
  </dl>
}

function Wizard({ heading, done, busy, saveLabel, note, onBack, onCancel, onSubmit, children }: {
  heading: string; done: boolean; busy: boolean; saveLabel: string; note: string;
  onBack: () => void; onCancel: () => void; onSubmit: (event: FormEvent<HTMLFormElement>) => void; children: ReactNode;
}) {
  const ref = useRef<HTMLHeadingElement>(null)
  const id = useId()
  useEffect(() => { ref.current?.focus() }, [done])
  return <Card padding={4} className="gap-3 sm:p-6">
    <form className="flex max-w-200 flex-col gap-4" onSubmit={onSubmit} aria-labelledby={id} noValidate>
      <div>
        <Heading level={2} size="lg" ref={ref} tabIndex={-1} id={id}>{heading}</Heading>
        <Text color="subtle">Step {done ? '2' : '1'} of 2 · {done ? 'Review and save' : 'Enter details'}</Text>
      </div>
      {children}
      {done && <Text color="subtle">{note}</Text>}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" disabled={busy}>{busy ? 'Saving…' : done ? saveLabel : 'Review details'}</Button>
        {done && <Button type="button" appearance="secondary" disabled={busy} onClick={onBack}>Back</Button>}
        <Button type="button" appearance="secondary" disabled={busy} onClick={onCancel}>Cancel</Button>
      </div>
    </form>
  </Card>
}

type Place = 'remote' | 'local'
const placeItems: { value: Place; label: string }[] = [
  { value: 'remote', label: 'A remote VPS' }, { value: 'local', label: 'This machine' },
]
export const localHostCompose = `    extra_hosts:
      - "host.docker.internal:host-gateway"`

function HostWizard({ initial, refs, busy, localHost, onSave, onCancel }: {
  initial?: Host; refs: string[]; busy: boolean; localHost?: string;
  onSave: (host: HostValues & { expectedRevision?: number }) => void; onCancel: () => void;
}) {
  const [place, setPlace] = useState<Place>(initial && localHost && initial.ip === localHost ? 'local' : 'remote')
  const [name, setName] = useState(initial?.name ?? '')
  const [role, setRole] = useState<HostRole>(initial?.role ?? 'either')
  const [ip, setIP] = useState(initial?.ip ?? '')
  const local = place === 'local'
  const lockedIP = local && Boolean(localHost)
  function choosePlace(next: Place) {
    setPlace(next)
    setFieldErrors({})
    setProblem('')
    if (next === 'local') {
      if (localHost) setIP(localHost)
      if (!name.trim()) setName('This machine')
      setRole('source')
    } else if (localHost && ip === localHost) {
      setIP('')
      if (name === 'This machine') setName('')
    }
  }
  const [port, setPort] = useState(initial ? String(initial.sshPort) : '22')
  const [user, setUser] = useState(initial?.sshUser ?? '')
  const [fingerprint, setFingerprint] = useState(initial?.hostKeyFingerprint ?? '')
  const [credentialRef, setCredentialRef] = useState(initial?.credentialRef ?? '')
  const [stackPath, setStackPath] = useState(initial?.stackPath ?? '')
  const [review, setReview] = useState<HostValues>()
  const [problem, setProblem] = useState('')
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({})
  const nameRef = useRef<HTMLInputElement>(null)
  const ipRef = useRef<HTMLInputElement>(null)
  const portRef = useRef<HTMLInputElement>(null)
  const userRef = useRef<HTMLInputElement>(null)
  const fingerprintRef = useRef<HTMLInputElement>(null)
  const stackRef = useRef<HTMLInputElement>(null)
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (review) {
      onSave({ ...review, ...(initial?.revision ? { expectedRevision: initial.revision } : {}) })
      return
    }
    const host = {
      name: name.trim(), role, ip: ip.trim(), sshPort: Number(port),
      sshUser: user.trim(), hostKeyFingerprint: fingerprint.trim(), credentialRef,
      stackPath: stackPath.trim() === '/opt/pangolin' ? '' : stackPath.trim(),
    }
    const nextErrors: Record<string, string> = {}
    if (!host.name || host.name.length > 64) {
      nextErrors.name = 'Enter a host label of 1 to 64 characters.'
    }
    const ipProblem = addressProblem(host.ip, local)
    if (ipProblem) {
      nextErrors.ip = ipProblem
    }
    if (!/^\d{1,5}$/.test(port) || host.sshPort < 1 || host.sshPort > 65535) {
      nextErrors.port = 'SSH port must be an integer from 1 to 65535.'
    }
    if (!/^[a-z_][a-z0-9_-]{0,31}$/.test(host.sshUser) || host.sshUser === 'root') {
      nextErrors.user = 'Enter a dedicated non-root SSH user using lowercase letters, digits, underscores or hyphens.'
    }
    if (!/^SHA256:[A-Za-z0-9+/]{43}$/.test(host.hostKeyFingerprint)) {
      nextErrors.fingerprint = 'Enter the complete SHA256 fingerprint as shown by OpenSSH. Do not paste the private key.'
    }
    if (credentialRef && !refs.includes(credentialRef)) {
      nextErrors.credentialRef = 'Select a configured mounted credential reference or choose Not enrolled.'
    }
    if (host.stackPath && !validStackPath(host.stackPath)) {
      nextErrors.stackPath = 'Enter an absolute folder such as /srv/pangolin, using only letters, digits, dots, dashes and underscores.'
    }
    const orderedKeys = ['name', 'ip', 'port', 'user', 'fingerprint', 'stackPath', 'credentialRef'] as const
    const firstKey = orderedKeys.find(key => Boolean(nextErrors[key]))
    if (firstKey) {
      setFieldErrors(nextErrors)
      setProblem(nextErrors[firstKey] ?? 'Review the highlighted fields before continuing.')
      const focusTarget = firstKey === 'name' ? nameRef.current
        : firstKey === 'ip' ? ipRef.current
        : firstKey === 'port' ? portRef.current
        : firstKey === 'user' ? userRef.current
        : firstKey === 'fingerprint' ? fingerprintRef.current
        : firstKey === 'stackPath' ? stackRef.current
        : null
      requestAnimationFrame(() => focusTarget?.focus())
      return
    }
    setFieldErrors({})
    setProblem('')
    setReview(host)
  }
  return <Wizard heading={review ? 'Review VPS host' : initial ? 'Edit VPS host' : 'Add a VPS host'} done={Boolean(review)}
    busy={busy} saveLabel="Save host" note="This saves the profile only. The controller won’t attempt an SSH connection."
    onBack={() => setReview(undefined)} onCancel={onCancel} onSubmit={submit}>
    {problem && <Banner type="danger" title={problem} />}
    {review ? <Summary rows={[
      ['Host label', review.name], ['Role', roleLabel(review.role)], ['IP address', review.ip], ['SSH port', String(review.sshPort)],
      ['SSH username', review.sshUser], ['Verified host fingerprint', review.hostKeyFingerprint], ['Pangolin folder', review.stackPath || '/opt/pangolin'],
      ['Mounted credential', review.credentialRef || 'Not enrolled'],
    ]}/> : <>
      {!initial && <Choices label="Where does Pangolin run?" value={place} options={placeItems} disabled={busy} onChange={choosePlace} />}
      {local && localHost && <Banner type="info" title="The dashboard signs in to this machine over SSH, just like a VPS">
        Create the <code>pabu</code> login and SSH key on this machine as for a VPS, then fill in the rest below. Docker reaches this machine at {localHost}, so that address is filled in for you.
      </Banner>}
      {local && !localHost && <Banner type="warning" title="The dashboard can’t see this machine yet">
        <div className="flex min-w-0 flex-col gap-2">
          <Text>Add these lines to the controller service in <code>compose.yml</code>, under <code>ports</code>, then run <code>docker compose up -d</code> and reload this page:</Text>
          <pre className="max-w-full overflow-x-auto rounded-input bg-surface-background-secondary px-2 py-1 font-mono text-sm">{localHostCompose}</pre>
          <div><CopyButton value={localHostCompose} label="Copy lines" ariaLabel="Copy the compose.yml lines" /></div>
          <Text>Or enter this machine’s network IP address below, such as 192.168.1.20.</Text>
        </div>
      </Banner>}
      <div className="grid gap-4 sm:grid-cols-2 sm:items-start">
        <Field label="Host label" description="A name you’ll recognize, such as Pangolin." error={fieldErrors.name}><Input ref={nameRef} value={name} maxLength={64} disabled={busy} onChange={event => { setName(event.target.value); setFieldErrors(prev => ({ ...prev, name: '' })) }} /></Field>
        <Field label="IP address" description={lockedIP ? 'Docker’s address for this machine.' : local ? 'This machine’s network IP address. Not localhost.' : 'Your VPS’s public IP, without a port.'} error={fieldErrors.ip}><Input ref={ipRef} value={ip} maxLength={45} autoComplete="off" spellCheck={false} placeholder={local ? '192.168.1.20' : '203.0.113.10'} readOnly={lockedIP} disabled={busy} onChange={event => { setIP(event.target.value); setFieldErrors(prev => ({ ...prev, ip: '' })) }} /></Field>
        <Field label="SSH port" description="Usually 22." error={fieldErrors.port}><Input ref={portRef} value={port} inputMode="numeric" maxLength={5} disabled={busy} onChange={event => { setPort(event.target.value); setFieldErrors(prev => ({ ...prev, port: '' })) }} /></Field>
        <Field label="SSH username" description="A dedicated account, not root." error={fieldErrors.user}><Input ref={userRef} value={user} maxLength={32} autoComplete="off" spellCheck={false} placeholder="pabu" disabled={busy} onChange={event => { setUser(event.target.value); setFieldErrors(prev => ({ ...prev, user: '' })) }} /></Field>
      </div>
      {!local && <Choices label="Host role" value={role} options={roleItems} disabled={busy} onChange={setRole} />}
      <Field label="Verified SHA256 host fingerprint" description={<>Run <code>ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub</code> on {local ? 'this machine' : 'the VPS'} and copy the part that starts with SHA256:. A verified ECDSA or RSA fingerprint works too.</>} error={fieldErrors.fingerprint}>
        <Input ref={fingerprintRef} value={fingerprint} maxLength={50} autoComplete="off" spellCheck={false} placeholder="SHA256:…" disabled={busy} onChange={event => { setFingerprint(event.target.value); setFieldErrors(prev => ({ ...prev, fingerprint: '' })) }} />
      </Field>
      <Field label="Pangolin folder" description="Where Pangolin's docker-compose.yml is on this server. Leave empty for /opt/pangolin. Check prerequisites shows where Pangolin is running." error={fieldErrors.stackPath}>
        <Input ref={stackRef} value={stackPath} maxLength={200} autoComplete="off" spellCheck={false} placeholder="/opt/pangolin" disabled={busy} onChange={event => { setStackPath(event.target.value); setFieldErrors(prev => ({ ...prev, stackPath: '' })) }} />
      </Field>
      <Field label="Mounted SSH credential" nativeLabel={false} error={fieldErrors.credentialRef}
        description="A reference is bound to the VPS address, SSH user and verified fingerprint. Never paste a private key here.">
        <Select placeholder="Not enrolled" value={credentialRef} disabled={busy} onValueChange={value => {
          if (typeof value !== 'string') return
          setCredentialRef(value)
          setFieldErrors(prev => ({ ...prev, credentialRef: '' }))
        }}>
          <Select.Item value="">Not enrolled</Select.Item>
          {refs.map(ref => <Select.Item className="wrap-anywhere" key={ref} value={ref}>{ref}</Select.Item>)}
        </Select>
      </Field>
      {!refs.length && <Banner type="warning" title="Use a key during setup">Save as not enrolled. Supply your key when configuring backups, updating a VPS or starting a move.</Banner>}
    </>}
  </Wizard>
}

function DomainWizard({ initial, hosts, busy, onSave, onCancel }: {
  initial?: Domain; hosts: Host[]; busy: boolean; onSave: (domain: DomainValues & { expectedRevision?: number }) => void; onCancel: () => void;
}) {
  const [name, setName] = useState(initial?.name ?? '')
  const [provider, setProvider] = useState<Provider>(initial?.provider ?? 'manual')
  const [zone, setZone] = useState(initial?.zoneId ?? '')
  const [recordType, setRecordType] = useState<RecordType>(initial?.recordType ?? 'A')
  const [expectedIp, setExpectedIP] = useState(initial?.expectedIp ?? '')
  const [hostId, setHostID] = useState(initial ? String(initial.hostId) : '')
  const [review, setReview] = useState<DomainValues>()
  const [problem, setProblem] = useState('')
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({})
  const nameRef = useRef<HTMLInputElement>(null)
  const ipRef = useRef<HTMLInputElement>(null)
  const zoneRef = useRef<HTMLInputElement>(null)
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (review) {
      onSave({ ...review, ...(initial?.revision ? { expectedRevision: initial.revision } : {}) })
      return
    }
    const domain = {
      name: name.trim().toLowerCase().replace(/\.$/, ''), provider, hostId: Number(hostId),
      zoneId: provider === 'cloudflare' ? zone.trim().toLowerCase() : '', recordType, expectedIp: expectedIp.trim(),
    }
    const nextErrors: Record<string, string> = {}
    const wildcard = domain.name.startsWith('*.')
    if (!(wildcard ? domain.recordType === 'A' && domain.name.length <= 253 && exactDomain(domain.name.slice(2)) : exactDomain(domain.name))) {
      nextErrors.name = 'Enter an exact DNS hostname or a leading wildcard on an A record, without a URL or IP.'
    }
    if (provider === 'cloudflare' && !/^[0-9a-f]{32}$/.test(domain.zoneId)) {
      nextErrors.zoneId = 'Enter the 32-character Cloudflare zone ID, not an API token.'
    }
    if (!literalAddress(domain.expectedIp) || (recordType === 'AAAA') !== domain.expectedIp.includes(':')) {
      nextErrors.expectedIp = 'Enter a public ' + (recordType === 'AAAA' ? 'IPv6' : 'IPv4') + ' address for this DNS record.'
    }
    if (!hosts.some(host => host.id === domain.hostId)) {
      nextErrors.hostId = 'Select the VPS host for this domain.'
    }
    const orderedKeys = ['name', 'expectedIp', 'zoneId', 'hostId'] as const
    const firstKey = orderedKeys.find(key => Boolean(nextErrors[key]))
    if (firstKey) {
      setFieldErrors(nextErrors)
      setProblem(nextErrors[firstKey] ?? 'Review the highlighted fields before continuing.')
      const focusTarget = firstKey === 'name' ? nameRef.current
        : firstKey === 'expectedIp' ? ipRef.current
        : firstKey === 'zoneId' ? zoneRef.current
        : null
      requestAnimationFrame(() => focusTarget?.focus())
      return
    }
    setFieldErrors({})
    setProblem('')
    setReview(domain)
  }
  return <Wizard heading={review ? 'Review domain' : initial ? 'Edit domain' : 'Add a domain'} done={Boolean(review)}
    busy={busy} saveLabel="Save domain" note="This saves the domain profile only. DNS records won’t be looked up or changed."
    onBack={() => setReview(undefined)} onCancel={onCancel} onSubmit={submit}>
    {problem && <Banner type="danger" title={problem} />}
    {review ? <Summary rows={[
      ['DNS record name', review.name], ['DNS provider', providerLabel(review.provider)],
      ['Record type', review.recordType], ['Expected public IP', review.expectedIp],
      ['Linked VPS host', hosts.find(host => host.id === review.hostId)?.name ?? 'Unavailable'],
      ...(review.zoneId ? [['Cloudflare zone ID', review.zoneId] as const] : []),
    ]}/> : <>
      <Field label="DNS record name" description="Enter a hostname, or a leading wildcard on an A record such as *.lab.example.com." error={fieldErrors.name}><Input ref={nameRef} value={name} maxLength={254} placeholder="gateway.example.com" autoComplete="off" spellCheck={false} disabled={busy} onChange={event => { setName(event.target.value); setFieldErrors(prev => ({ ...prev, name: '' })) }} /></Field>
      <Choices label="DNS provider" options={providerItems} value={provider} disabled={busy} onChange={setProvider} />
      <Choices<RecordType> label="DNS record type" options={[{ value: 'A', label: 'A (IPv4)' }, { value: 'AAAA', label: 'AAAA (IPv6)' }]} value={recordType} disabled={busy} onChange={setRecordType} />
      <Field label="Expected public IP" description="The public address stored in this record, separate from the VPS’s SSH IP. A proxied record may return a different address." error={fieldErrors.expectedIp}>
        <Input ref={ipRef} value={expectedIp} maxLength={45} autoComplete="off" spellCheck={false} disabled={busy} onChange={event => { setExpectedIP(event.target.value); setFieldErrors(prev => ({ ...prev, expectedIp: '' })) }} />
      </Field>
      {provider === 'cloudflare' && <Field label="Cloudflare zone ID" description="Use the zone identifier from Cloudflare. Do not enter an API token." error={fieldErrors.zoneId}><Input ref={zoneRef} value={zone} maxLength={32} autoComplete="off" spellCheck={false} disabled={busy} onChange={event => { setZone(event.target.value); setFieldErrors(prev => ({ ...prev, zoneId: '' })) }} /></Field>}
      <Field label="Linked VPS host" nativeLabel={false} error={fieldErrors.hostId}>
        <Select placeholder="Select a VPS host" value={hostId || null} disabled={busy} onValueChange={value => {
          if (typeof value !== 'string') return
          setHostID(value)
          setFieldErrors(prev => ({ ...prev, hostId: '' }))
        }}>
          {hosts.map(host => <Select.Item className="wrap-anywhere" key={host.id} value={String(host.id)}>{host.name}</Select.Item>)}
        </Select>
      </Field>
    </>}
  </Wizard>
}

export function HostsDns({ section, readOnly = false }: { section?: 'vps' | 'domains'; readOnly?: boolean }) {
  const [data, setData] = useState<Inventory>()
  const [generation, setGeneration] = useState(0)
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState('')
  const [busy, setBusy] = useState(false)
  const [editor, setEditor] = useState<Editor>()
  const [dnsResults, setDNSResults] = useState<Record<number, DNSObservation>>({})
  const [hostResults, setHostResults] = useState<Record<number, HostPreflight>>({})
  const [providerResults, setProviderResults] = useState<Record<number, ProviderObservation>>({})
  const [now, setNow] = useState(Date.now)
  const hasObservations = Object.keys(dnsResults).length + Object.keys(hostResults).length + Object.keys(providerResults).length > 0
  useEffect(() => {
    if (!hasObservations) return
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [hasObservations])
  const [checking, setChecking] = useState<{ resource: 'hosts' | 'domains' | 'provider'; id: number }>()
  const hostChecks = useResource(readHostChecks)
  const managed = useManaged()
  const backupHostId = managed.data?.backups.managed && managed.data.backups.enabled ? managed.data.backups.hostId : undefined
  function rememberCheck(next: HostCheck) {
    hostChecks.setData(previous => [...(previous ?? []).filter(c => c.hostId !== next.hostId), next])
  }
  const [notice, setNotice] = useState<{ type: 'success' | 'danger'; text: string }>()
  const [exporting, setExporting] = useState(false)
  const inFlight = useRef(false)
  const opener = useRef<HTMLButtonElement>(null)
  const heading = useRef<HTMLHeadingElement>(null)

  function latestObservation(list: PersistedObservation[] | undefined, kind: string, targetId: number): PersistedObservation | undefined {
    return list?.find(obs => obs.kind === kind && obs.targetId === targetId)
  }

  async function handleExport() {
    if (exporting) return
    setExporting(true)
    setNotice(undefined)
    try {
      const exported = await exportInventoryJson()
      const blob = new Blob([exported.text], { type: 'application/json' })
      const url = URL.createObjectURL(blob)
      const anchor = document.createElement('a')
      anchor.href = url
      anchor.download = exported.filename
      document.body.appendChild(anchor)
      anchor.click()
      anchor.remove()
      URL.revokeObjectURL(url)
    } catch (error) {
      setNotice({ type: 'danger', text: error instanceof InventoryError ? error.message : 'Couldn’t export host and DNS profiles.' })
    } finally {
      setExporting(false)
    }
  }

  useEffect(() => {
    const controller = new AbortController()
    readInventory(controller.signal).then(
      inventory => {
        if (!controller.signal.aborted) { setData(inventory); setLoading(false); setLoadError('') }
      },
      error => {
        if (!controller.signal.aborted) {
          setLoading(false)
          setLoadError(error instanceof InventoryError && error.status === 404
            ? 'This controller doesn’t provide the Hosts & DNS inventory API.' : 'Couldn’t load VPS hosts and domains.')
        }
      },
    )
    return () => controller.abort()
  }, [generation])

  const hasInventory = data !== undefined
  useEffect(() => {
    if (!hasInventory || !section) return
    document.getElementById('registered-' + section)?.focus()
  }, [hasInventory, section])

  function refresh() {
    setDNSResults({})
    setHostResults({})
    setProviderResults({})
    setLoading(true)
    setLoadError('')
    setGeneration(value => value + 1)
  }
  function open(event: MouseEvent<HTMLButtonElement>, next: Editor) {
    opener.current = event.currentTarget
    setNotice(undefined)
    setEditor(next)
  }
  function close() {
    setEditor(undefined)
    requestAnimationFrame(() => {
      if (opener.current?.isConnected && !opener.current.disabled) opener.current.focus()
      else heading.current?.focus()
    })
  }
  async function mutate(change: () => Promise<void>, success: string) {
    if (inFlight.current || loading || loadError || readOnly) return
    inFlight.current = true
    setBusy(true)
    setNotice(undefined)
    try {
      await change()
      setNotice({ type: 'success', text: success })
      close()
      refresh()
    } catch (error) {
      if (error instanceof InventoryError) {
        setNotice({ type: 'danger', text: error.message })
      } else {
        setNotice({ type: 'danger', text: 'The controller’s response couldn’t be confirmed. Check the inventory before trying the action again.' })
        close()
        refresh()
      }
    } finally {
      setBusy(false)
      inFlight.current = false
    }
  }

  async function check(resource: 'hosts' | 'domains' | 'provider', id: number) {
    if (inFlight.current || loading || loadError || editor || readOnly) return
    inFlight.current = true
    setChecking({ resource, id })
    setNotice(undefined)
    if (resource === 'hosts') setHostResults(previous => { const next = { ...previous }; delete next[id]; return next })
    else if (resource === 'domains') setDNSResults(previous => { const next = { ...previous }; delete next[id]; return next })
    else setProviderResults(previous => { const next = { ...previous }; delete next[id]; return next })
    try {
      if (resource === 'hosts') {
        const result = await observeHost(id)
        setNow(Date.now())
        setHostResults(previous => ({ ...previous, [id]: result }))
        setNotice({ type: 'success', text: 'SSH preflight observation recorded for this visit.' })
      } else if (resource === 'provider') {
        const result = await observeProvider(id)
        setNow(Date.now())
        setProviderResults(previous => ({ ...previous, [id]: result }))
        setNotice({ type: 'success', text: 'Provider API observation recorded for this visit.' })
      } else {
        const result = await observeDNS(id)
        setNow(Date.now())
        setDNSResults(previous => ({ ...previous, [id]: result }))
        setNotice({ type: 'success', text: 'Controller DNS observation recorded for this visit.' })
      }
    } catch (error) {
      setNotice({ type: 'danger', text: error instanceof InventoryError ? error.message : 'Couldn’t complete the check. Try again.' })
    } finally {
      setChecking(undefined)
      inFlight.current = false
    }
  }

  const locked = Boolean(editor || checking) || busy || loading || Boolean(loadError) || readOnly
  return <section className="flex flex-col gap-4" aria-labelledby="inventory-heading">
    <div className="flex flex-wrap items-start justify-between gap-3">
      <div className="flex min-w-0 flex-1 basis-80 flex-col gap-1">
        <Heading level={2} size="xl" id="inventory-heading" ref={heading} tabIndex={-1}>Host and DNS profiles</Heading>
        <Text color="subtle">Link each hostname to a VPS. Saving a profile never connects to a host or changes DNS.</Text>
      </div>
      <div className="flex flex-wrap gap-2">
        <Button type="button" startIcon={Download} appearance="secondary" disabled={!data || exporting || busy} onClick={() => { void handleExport() }}>
          {exporting ? 'Exporting…' : 'Export JSON'}
        </Button>
        <Button type="button" startIcon={RefreshCw} appearance="secondary" disabled={Boolean(editor || checking) || loading || busy} onClick={refresh}>
          {loading ? 'Refreshing…' : loadError ? 'Retry' : 'Refresh'}
        </Button>
      </div>
    </div>
    <div className="flex flex-wrap gap-x-4 gap-y-2">
      <Link href="#hosts/vps">Manage hosts</Link>
      <Link href="#hosts/domains">Map DNS records</Link>
      <Link href="#rehearsal">Continue to VPS migration</Link>
    </div>
    <details>
      <summary className="cursor-pointer font-semibold">Connect credentials and run checks</summary>
      <Text color="subtle">Save a public VPS with its verified fingerprint. You can supply the key in Backups, Updates or VPS migration. The optional read-only SSH preflight uses a separately mounted credential.</Text>
      <Text color="subtle">For provider checks, configure a read-only reference in PABU_DNS_READ_ENROLLMENTS. Save the mapped record, then check public DNS and the provider separately. Never paste API keys here.</Text>
    </details>
    <span className="sr-only" role="status">{loading ? 'Loading host and DNS profiles' : ''}</span>
    {loadError && <Banner type="danger" title={loadError}>{data ? 'Showing the last retrieved profiles. Refresh before making changes.' : 'Check the controller connection and retry.'}</Banner>}
    {notice && editor?.kind !== 'remove' && <Banner type={notice.type} title={notice.text} onDismiss={() => setNotice(undefined)} />}
    {loading && !data && <Card aria-hidden="true"><Skeleton className="h-5 w-40" /><Skeleton className="h-12 w-full" /></Card>}
    {data && <>
      {editor?.kind === 'host' && <HostWizard initial={editor.record} refs={data.credentialRefs} busy={busy} localHost={data.localHost} onCancel={close}
        onSave={values => void mutate(() => storeHost(values, editor.record?.id), 'VPS host saved. SSH was not checked.')} />}
      {editor?.kind === 'domain' && <DomainWizard initial={editor.record} hosts={data.hosts} busy={busy} onCancel={close}
        onSave={values => void mutate(() => storeDomain(values, editor.record?.id), 'Domain profile saved. DNS was not checked or changed.')} />}
      {editor?.kind === 'remove' && <ConfirmDialog open destructive busy={busy} disabled={readOnly}
        title={`Remove ${editor.label}?`} confirmLabel="Confirm removal"
        description="This removes the saved controller profile only. It won’t change the VPS or any DNS records."
        onOpenChange={open => { if (!open) close() }}
        onConfirm={() => void mutate(() => removeInventory(editor.resource, editor.id, editor.revision), 'Profile removed.')}>
        {notice && <Banner type={notice.type} title={notice.text} />}
      </ConfirmDialog>}
      <section className="flex flex-col gap-3" aria-labelledby="registered-vps">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Heading level={3} size="lg" id="registered-vps" tabIndex={-1}>VPS hosts</Heading>
          <Button type="button" startIcon={Plus} appearance={!data.hosts.length && !editor ? 'primary' : 'secondary'} disabled={locked} onClick={event => open(event, { kind: 'host' })}>Add VPS</Button>
        </div>
        {!data.hosts.length ? <Card padding={4} className="gap-3 sm:p-6">
          <Heading level={4} size="base">No VPS hosts yet</Heading>
          <Text color="subtle">Add the server that runs Pangolin. If Pangolin runs on the same machine as this dashboard, choose This machine in the form.</Text>
        </Card> :
          <ul className="flex flex-col gap-3">{data.hosts.map(host => {
            const linked = data.domains.filter(domain => domain.hostId === host.id).length
            const preflight = hostResults[host.id]
            const persistedHostObs = latestObservation(data.hostObservations, 'preflight', host.id)
            const enrolled = usesMountedKey(data, host)
            const enrollmentChanged = !enrolled && Boolean(host.credentialRef)
            const probing = checking?.resource === 'hosts' && checking.id === host.id
            return <li key={host.id}><Card padding={4} className="gap-3 sm:p-6">
              <div className="flex flex-wrap items-center gap-2">
                <Heading level={4} size="base" className="wrap-anywhere">{host.name}</Heading>
                {data.localHost && host.ip === data.localHost && <Badge color="blue">This machine</Badge>}
                <Badge>{roleLabel(host.role)}</Badge><Badge>{enrollmentChanged ? 'Enrollment changed' : !enrolled ? 'Not enrolled' : preflight ? observationRecent(preflight.observedAt, now) ? 'SSH observed' : 'SSH check not current' : persistedHostObs?.fresh ? 'SSH check saved' : 'SSH not checked'}</Badge>
              </div>
              <Text color="subtle" className="wrap-anywhere">{host.sshUser}@{host.ip.includes(':') ? '[' + host.ip + ']' : host.ip}:{host.sshPort} · Pangolin folder {host.stackPath || '/opt/pangolin'}</Text>
              <Text color="subtle" className="wrap-anywhere">{data.serviceIpv4?.[host.id]
                ? 'Public IPv4 for moves: ' + data.serviceIpv4[host.id] + (data.serviceIpv4[host.id] === host.ip ? '' : ' (from the SSH enrollment)')
                : 'No public IPv4 for moves. A private SSH address needs serviceIPv4 in its enrollment.'}</Text>
              <div className="flex flex-wrap items-center gap-2">
                <Text className="wrap-anywhere" size="sm">Host fingerprint: {host.hostKeyFingerprint}</Text>
                <CopyButton value={host.hostKeyFingerprint} label="Copy fingerprint" ariaLabel={`Copy SSH fingerprint for ${host.name}`} />
              </div>
              {persistedHostObs && !preflight && (
                <Text size="sm" color="subtle">
                  Last saved check ({formatDateTime(persistedHostObs.observedAt)}): {persistedHostObs.status === 'ok' ? 'SSH preflight passed' : persistedHostObs.status}
                  {!persistedHostObs.fresh ? ' (stale — run preflight again)' : ''}
                </Text>
              )}
              {preflight && <Card emphasis="subtle">
                <Heading level={5} size="base">Host preflight observations</Heading>
                <Text>Compose project: {preflight.project} · Free space: {Math.floor(preflight.freeBytes / 1048576).toLocaleString()} MiB</Text>
                <ul className="list-disc ps-5">{preflight.ports.map(port => <li key={port.protocol + ':' + port.port}>
                  {port.protocol.toUpperCase()} {port.port}: {port.state === 'unknown_forwarding' ? 'Forwarding / NAT could not be inspected' : port.busy ? 'Busy on host' : 'Not observed in use'}
                </li>)}</ul>
                <Text size="sm" color="subtle">Checked {formatDateTime(preflight.observedAt)}. A local bind observation does not prove that the port is reachable from outside.</Text>
              </Card>}
              {host.id === backupHostId && <Banner type="info" title="Backups use this VPS">
                Changing its address, SSH port, user or fingerprint pauses backups until you confirm them again in Settings, Backups &amp; schedule.
              </Banner>}
              <HostPrerequisites host={host} report={hostChecks.data?.find(c => c.hostId === host.id)} savedKey={host.id === backupHostId} mountedKey={enrolled}
                disabled={busy || locked} onChecked={rememberCheck}
                onUseFolder={folder => void mutate(() => storeHost({ name: host.name, role: host.role, ip: host.ip, sshPort: host.sshPort, sshUser: host.sshUser,
                  hostKeyFingerprint: host.hostKeyFingerprint, credentialRef: host.credentialRef, stackPath: folder,
                  ...(host.revision ? { expectedRevision: host.revision } : {}) }, host.id), 'Pangolin folder saved. Check prerequisites again.')} />
              {!enrolled && <Text size="sm" color="subtle">{enrollmentChanged
                ? 'This VPS no longer matches its SSH enrollment ' + host.credentialRef + '. Check its address, port, SSH user and fingerprint in Edit, or supply a key where you use it.'
                : 'Assign a mounted SSH credential in Edit before running SSH preflight.'}</Text>}
              {linked > 0 && <Text size="sm" color="subtle">Move or remove the {linked === 1 ? 'linked domain' : 'linked domains'} before removing this VPS.</Text>}
              <div className="flex flex-wrap gap-2">
                <Button type="button" appearance="secondary" disabled={locked} aria-label={'Edit ' + host.name} onClick={event => open(event, { kind: 'host', record: host })}>Edit</Button>
                <Button type="button" appearance="secondary" disabled={locked || !enrolled} aria-label={'Run SSH preflight for ' + host.name} onClick={() => void check('hosts', host.id)}>{probing ? 'Checking…' : 'Run SSH preflight'}</Button>
                <Button type="button" appearance="secondary" disabled={locked || linked > 0} aria-label={'Remove ' + host.name} onClick={event => open(event, { kind: 'remove', resource: 'hosts', id: host.id, revision: host.revision, label: host.name })}>Remove</Button>
              </div>
            </Card></li>
          })}</ul>}
      </section>
      <section className="flex flex-col gap-3" aria-labelledby="registered-domains">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Heading level={3} size="lg" id="registered-domains" tabIndex={-1}>Domains</Heading>
          <Button type="button" startIcon={Plus} appearance={data.hosts.length && !data.domains.length && !editor ? 'primary' : 'secondary'} disabled={locked || !data.hosts.length} onClick={event => open(event, { kind: 'domain' })}>Add domain</Button>
        </div>
        {!data.domains.length ? <Card padding={4} className="gap-3 sm:p-6">
          <Heading level={4} size="base">No domain profiles yet</Heading>
          <Text color="subtle">{data.hosts.length ? 'Add each exact hostname and choose its provider and VPS.' : 'Add a VPS host first, then link a domain to it.'}</Text>
        </Card> :
          <ul className="flex flex-col gap-3">{data.domains.map(domain => {
          const observed = dnsResults[domain.id]
          const persistedDnsObs = latestObservation(data.domainObservations, 'dns', domain.id)
          const probing = checking?.resource === 'domains' && checking.id === domain.id
          const checkingProvider = checking?.resource === 'provider' && checking.id === domain.id
          const providerResult = providerResults[domain.id]
          const name = domain.name + ' ' + domain.recordType
          const wildcard = domain.name.startsWith('*.')
          return <li key={domain.id}><Card padding={4} className="gap-3 sm:p-6">
            <div className="flex flex-wrap items-center gap-2"><Heading level={4} size="base" className="wrap-anywhere">{domain.name}</Heading><Badge>{domain.recordType}</Badge><Badge>{providerLabel(domain.provider)}</Badge>{domain.hostIpMismatch && <Badge>IP differs from VPS</Badge>}<Badge>{observed ? !observationRecent(observed.observedAt, now) ? 'DNS check not current' : observed.status === 'match' ? 'Expected answer observed' : 'Needs review' : persistedDnsObs?.fresh ? 'Saved check available' : 'DNS not checked'}</Badge></div>
            <Text color="subtle" className="wrap-anywhere">Linked VPS: {data.hosts.find(host => host.id === domain.hostId)?.name ?? 'Unavailable'} · Expected public IP: {domain.expectedIp}</Text>
            {domain.hostIpMismatch && (
              <Banner type="warning" title="Expected DNS IP differs from the linked VPS address">
                Verify whether a proxy or edge VIP is intentional before rehearsal or cutover.
              </Banner>
            )}
            {persistedDnsObs && !observed && (
              <Text size="sm" color="subtle">
                Last saved DNS check ({formatDateTime(persistedDnsObs.observedAt)}): {persistedDnsObs.status === 'match' ? 'expected answer' : persistedDnsObs.status.replace('_', ' ')}
                {!persistedDnsObs.fresh ? ' (stale — run check again)' : ''}
              </Text>
            )}
            {wildcard && <Text color="subtle">{domain.provider === 'cloudflare' ?
              'Provider checks read the wildcard owner. Verify individual hostnames separately.' :
              'Review the wildcard owner in its provider dashboard. Verify individual hostnames separately.'}</Text>}
            {observed && <Card emphasis="subtle">
              <Heading level={5} size="base">{observed.status === 'match' ? 'Expected address returned' :
                observed.status === 'multiple' ? 'Multiple DNS answers returned' : observed.status === 'not_found' ? 'No DNS answer observed' : 'DNS answer differs from the expected address'}</Heading>
              <Text className="wrap-anywhere">Controller observed: {observed.answers.length ? observed.answers.join(', ') : 'No address'}. Expected: {observed.expectedIp}.</Text>
              <Text size="sm" color="subtle">Checked {formatDateTime(observed.observedAt)}. This is the controller’s DNS view, not provider API verification or proof of a safe cutover. Cloudflare proxying can return edge IPs rather than the origin.</Text>
            </Card>}
            {providerResult && <Card emphasis="subtle">
              <Heading level={5} size="base">{providerLabel(domain.provider)} API observation</Heading>
              <div className="flex flex-wrap items-center gap-2">
                <Badge>{!observationRecent(providerResult.observedAt, now) ? 'Provider check not current' : providerResult.status === 'match' && !providerResult.providerWarning ? 'Expected record observed' : 'Needs review'}</Badge>
                {providerResult.proxied && <Badge>Proxy on</Badge>}
              </div>
              <Text>{providerResult.status === 'match' ? 'The provider API returned the configured record.' :
                providerResult.status === 'multiple' ? 'The provider API returned multiple matching records.' :
                providerResult.status === 'not_found' ? 'The record was not found by the provider API.' :
                'The provider API returned a different record.'}</Text>
              {providerResult.providerWarning && <Text>Review the provider response in its dashboard before planning a cutover.</Text>}
              <Text size="sm" color="subtle">Checked {formatDateTime(providerResult.observedAt)}. Provider data is separate from public or authoritative DNS. It does not prove origin reachability or cutover readiness.</Text>
            </Card>}
            <div className="flex flex-wrap gap-2">
              <Button type="button" appearance="secondary" disabled={locked} aria-label={'Edit ' + name} onClick={event => open(event, { kind: 'domain', record: domain })}>Edit</Button>
              {!wildcard && <Button type="button" appearance="secondary" disabled={locked} aria-label={'Check DNS for ' + name} onClick={() => void check('domains', domain.id)}>{probing ? 'Checking…' : 'Check DNS'}</Button>}
              {(domain.provider === 'cloudflare' || (!wildcard && domain.provider !== 'manual')) && <Button type="button" appearance="secondary" disabled={locked} aria-label={'Check provider record for ' + name} onClick={() => void check('provider', domain.id)}>{checkingProvider ? 'Checking…' : 'Check provider record'}</Button>}
              <Button type="button" appearance="secondary" disabled={locked} aria-label={'Remove ' + name} onClick={event => open(event, { kind: 'remove', resource: 'domains', id: domain.id, revision: domain.revision, label: name })}>Remove</Button>
            </div>
          </Card></li>})}</ul>}
      </section>
    </>}
  </section>
}
