import { useEffect, useId, useRef, useState, type FormEvent, type MouseEvent, type ReactNode } from 'react'
import { Plus, RefreshCw } from 'lucide-react'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Field } from './yads/components/Field/Field'
import { Input } from './yads/components/Input/Input'
import { Skeleton } from './yads/components/Skeleton'
import { Heading, Text } from './yads/components/Text'
import {
  InventoryError, exactDomain, literalAddress, observationRecent, observeDNS, observeHost, observeProvider, readInventory, removeInventory, storeDomain, storeHost,
  type DNSObservation, type Domain, type DomainValues, type Host, type HostPreflight, type HostRole, type HostValues, type Inventory, type Provider, type ProviderObservation, type RecordType,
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
  { kind: 'remove'; resource: 'hosts' | 'domains'; id: number; label: string }

function Choices<T extends string>({ label, options, value, onChange, disabled }: {
  label: string; options: { value: T; label: string }[]; value: T;
  onChange: (value: T) => void; disabled: boolean;
}) {
  return <fieldset className="flex min-w-0 flex-col gap-2">
    <legend><Text render={<span />} weight="semibold">{label}</Text></legend>
    <div className="flex flex-wrap gap-2 pt-1">
      {options.map(option => <Button
        key={option.value} type="button" appearance={option.value === value ? 'primary' : 'secondary'}
        aria-pressed={option.value === value} disabled={disabled} onClick={() => onChange(option.value)}
      >{option.label}</Button>)}
    </div>
  </fieldset>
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
  return <Card padding={4}>
    <form className="flex flex-col gap-4" onSubmit={onSubmit} aria-labelledby={id} noValidate>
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

function HostWizard({ initial, refs, busy, onSave, onCancel }: {
  initial?: Host; refs: string[]; busy: boolean; onSave: (host: HostValues) => void; onCancel: () => void;
}) {
  const [name, setName] = useState(initial?.name ?? '')
  const [role, setRole] = useState<HostRole>(initial?.role ?? 'either')
  const [ip, setIP] = useState(initial?.ip ?? '')
  const [port, setPort] = useState(initial ? String(initial.sshPort) : '22')
  const [user, setUser] = useState(initial?.sshUser ?? '')
  const [fingerprint, setFingerprint] = useState(initial?.hostKeyFingerprint ?? '')
  const [credentialRef, setCredentialRef] = useState(initial?.credentialRef ?? '')
  const [review, setReview] = useState<HostValues>()
  const [problem, setProblem] = useState('')
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (review) { onSave(review); return }
    const host = {
      name: name.trim(), role, ip: ip.trim(), sshPort: Number(port),
      sshUser: user.trim(), hostKeyFingerprint: fingerprint.trim(), credentialRef,
    }
    if (!host.name || host.name.length > 64) { setProblem('Enter a host label of 1 to 64 characters.'); return }
    if (!literalAddress(host.ip)) { setProblem('Enter a literal IPv4 or IPv6 address, without brackets or a port.'); return }
    if (!/^\d{1,5}$/.test(port) || host.sshPort < 1 || host.sshPort > 65535) {
      setProblem('SSH port must be an integer from 1 to 65535.'); return
    }
    if (!/^[a-z_][a-z0-9_-]{0,31}$/.test(host.sshUser) || host.sshUser === 'root') {
      setProblem('Enter a dedicated non-root SSH user using lowercase letters, digits, underscores or hyphens.'); return
    }
    if (!/^SHA256:[A-Za-z0-9+/]{43}$/.test(host.hostKeyFingerprint)) {
      setProblem('Enter the complete SHA256 fingerprint as shown by OpenSSH. Do not paste the private key.'); return
    }
    if (credentialRef && !refs.includes(credentialRef)) { setProblem('Select a configured mounted credential reference or choose Not enrolled.'); return }
    setProblem('')
    setReview(host)
  }
  return <Wizard heading={review ? 'Review VPS host' : initial ? 'Edit VPS host' : 'Add a VPS host'} done={Boolean(review)}
    busy={busy} saveLabel="Save host" note="This saves the profile only. The controller won’t attempt an SSH connection."
    onBack={() => setReview(undefined)} onCancel={onCancel} onSubmit={submit}>
    {problem && <Banner type="danger" title={problem} />}
    {review ? <Summary rows={[
      ['Host label', review.name], ['Role', roleLabel(review.role)], ['IP address', review.ip], ['SSH port', String(review.sshPort)],
      ['SSH username', review.sshUser], ['Verified host fingerprint', review.hostKeyFingerprint], ['Mounted credential', review.credentialRef || 'Not enrolled'],
    ]}/> : <>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Host label"><Input value={name} maxLength={64} disabled={busy} onChange={event => setName(event.target.value)} /></Field>
        <Field label="IP address" description="Literal IPv4 or IPv6. Don’t include a port or brackets."><Input value={ip} maxLength={45} autoComplete="off" spellCheck={false} disabled={busy} onChange={event => setIP(event.target.value)} /></Field>
        <Field label="SSH port"><Input value={port} inputMode="numeric" maxLength={5} disabled={busy} onChange={event => setPort(event.target.value)} /></Field>
        <Field label="SSH username" description="Use a dedicated non-root account."><Input value={user} maxLength={32} autoComplete="off" spellCheck={false} disabled={busy} onChange={event => setUser(event.target.value)} /></Field>
      </div>
      <Choices label="Host role" value={role} options={roleItems} disabled={busy} onChange={setRole} />
      <Field label="Verified SHA256 host fingerprint" description="Verify this on the VPS console or another trusted channel before saving.">
        <Input value={fingerprint} maxLength={50} autoComplete="off" spellCheck={false} placeholder="SHA256:…" disabled={busy} onChange={event => setFingerprint(event.target.value)} />
      </Field>
      <Choices label="Mounted SSH credential" options={[{ value: '', label: 'Not enrolled' }, ...refs.map(ref => ({ value: ref, label: ref }))]} value={credentialRef} disabled={busy} onChange={setCredentialRef} />
      <Text size="sm" color="subtle">Only configured references are shown. A reference is bound to the VPS address, SSH user and verified fingerprint. Never paste a private key here.</Text>
      {!refs.length && <Banner type="warning" title="No mounted SSH credentials configured">You can save this profile as not enrolled. Configure a mounted credential before running preflight.</Banner>}
    </>}
  </Wizard>
}

function DomainWizard({ initial, hosts, busy, onSave, onCancel }: {
  initial?: Domain; hosts: Host[]; busy: boolean; onSave: (domain: DomainValues) => void; onCancel: () => void;
}) {
  const [name, setName] = useState(initial?.name ?? '')
  const [provider, setProvider] = useState<Provider>(initial?.provider ?? 'manual')
  const [zone, setZone] = useState(initial?.zoneId ?? '')
  const [recordType, setRecordType] = useState<RecordType>(initial?.recordType ?? 'A')
  const [expectedIp, setExpectedIP] = useState(initial?.expectedIp ?? '')
  const [hostId, setHostID] = useState(initial ? String(initial.hostId) : '')
  const [review, setReview] = useState<DomainValues>()
  const [problem, setProblem] = useState('')
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (review) { onSave(review); return }
    const domain = {
      name: name.trim().toLowerCase().replace(/\.$/, ''), provider, hostId: Number(hostId),
      zoneId: provider === 'cloudflare' ? zone.trim().toLowerCase() : '', recordType, expectedIp: expectedIp.trim(),
    }
    const wildcard = domain.name.startsWith('*.')
    if (!(wildcard ? domain.recordType === 'A' && domain.name.length <= 253 && exactDomain(domain.name.slice(2)) : exactDomain(domain.name))) {
      setProblem('Enter an exact DNS hostname or a leading wildcard on an A record, without a URL or IP.'); return
    }
    if (provider === 'cloudflare' && !/^[0-9a-f]{32}$/.test(domain.zoneId)) {
      setProblem('Enter the 32-character Cloudflare zone ID, not an API token.'); return
    }
    if (!literalAddress(domain.expectedIp) || (recordType === 'AAAA') !== domain.expectedIp.includes(':')) {
      setProblem('Enter a public ' + (recordType === 'AAAA' ? 'IPv6' : 'IPv4') + ' address for this DNS record.'); return
    }
    if (!hosts.some(host => host.id === domain.hostId)) { setProblem('Select the VPS host for this domain.'); return }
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
      <Field label="DNS record name" description="Enter a hostname, or a leading wildcard on an A record such as *.lab.example.com."><Input value={name} maxLength={254} placeholder="gateway.example.com" autoComplete="off" spellCheck={false} disabled={busy} onChange={event => setName(event.target.value)} /></Field>
      <Choices label="DNS provider" options={providerItems} value={provider} disabled={busy} onChange={setProvider} />
      <Choices<RecordType> label="DNS record type" options={[{ value: 'A', label: 'A (IPv4)' }, { value: 'AAAA', label: 'AAAA (IPv6)' }]} value={recordType} disabled={busy} onChange={setRecordType} />
      <Field label="Expected public IP" description="The public address stored in this record, separate from the VPS’s SSH IP. A proxied record may return a different address.">
        <Input value={expectedIp} maxLength={45} autoComplete="off" spellCheck={false} disabled={busy} onChange={event => setExpectedIP(event.target.value)} />
      </Field>
      {provider === 'cloudflare' && <Field label="Cloudflare zone ID" description="Use the zone identifier from Cloudflare. Do not enter an API token."><Input value={zone} maxLength={32} autoComplete="off" spellCheck={false} disabled={busy} onChange={event => setZone(event.target.value)} /></Field>}
      <Choices label="Linked VPS host" options={hosts.map(host => ({ value: String(host.id), label: host.name }))} value={hostId} disabled={busy} onChange={setHostID} />
    </>}
  </Wizard>
}

function Removal({ entry, busy, onCancel, onConfirm }: {
  entry: Extract<Editor, {kind: 'remove'}>; busy: boolean; onCancel: () => void; onConfirm: () => void;
}) {
  const heading = useRef<HTMLHeadingElement>(null)
  useEffect(() => { heading.current?.focus() }, [])
  return <Card padding={4}>
    <Heading ref={heading} tabIndex={-1} level={2} size="lg">Remove {entry.label}?</Heading>
    <Text color="subtle">This removes the saved controller profile only. It won’t change the VPS or any DNS records.</Text>
    <div className="flex flex-wrap gap-2">
      <Button type="button" appearance="secondary" disabled={busy} onClick={onCancel}>Cancel</Button>
      <Button type="button" appearance="destructive" disabled={busy} onClick={onConfirm}>
        {busy ? 'Removing…' : 'Confirm removal'}
      </Button>
    </div>
  </Card>
}

export function HostsDns({ section }: { section?: 'vps' | 'domains' }) {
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
  const [notice, setNotice] = useState<{ type: 'success' | 'danger'; text: string }>()
  const inFlight = useRef(false)
  const opener = useRef<HTMLButtonElement>(null)
  const heading = useRef<HTMLHeadingElement>(null)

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
    if (inFlight.current || loading || loadError) return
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
    if (inFlight.current || loading || loadError || editor) return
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

  const locked = Boolean(editor || checking) || busy || loading || Boolean(loadError)
  return <section className="flex max-w-240 flex-col gap-4" aria-labelledby="inventory-heading">
    <div className="flex flex-wrap items-start justify-between gap-3">
      <div>
        <Heading level={2} size="lg" id="inventory-heading" ref={heading} tabIndex={-1}>Host and DNS profiles</Heading>
        <Text color="subtle">Register source and destination VPSs and the exact hostnames they serve. Saving profiles never connects to hosts or changes DNS.</Text>
      </div>
      <Button type="button" startIcon={RefreshCw} appearance="secondary" disabled={Boolean(editor || checking) || loading || busy} onClick={refresh}>
        {loading ? 'Refreshing…' : loadError ? 'Retry' : 'Refresh'}
      </Button>
    </div>
    <span className="sr-only" role="status">{loading ? 'Loading host and DNS profiles' : ''}</span>
    {loadError && <Banner type="danger" title={loadError}>{data ? 'Showing the last retrieved profiles. Refresh before making changes.' : 'Check the controller connection and retry.'}</Banner>}
    {notice && <Banner type={notice.type} title={notice.text} onDismiss={() => setNotice(undefined)} />}
    {loading && !data && <Card aria-hidden="true"><Skeleton className="h-5 w-40" /><Skeleton className="h-12 w-full" /></Card>}
    {data && <>
      {editor?.kind === 'host' && <HostWizard initial={editor.record} refs={data.credentialRefs} busy={busy} onCancel={close}
        onSave={values => void mutate(() => storeHost(values, editor.record?.id), 'VPS host saved. SSH was not checked.')} />}
      {editor?.kind === 'domain' && <DomainWizard initial={editor.record} hosts={data.hosts} busy={busy} onCancel={close}
        onSave={values => void mutate(() => storeDomain(values, editor.record?.id), 'Domain profile saved. DNS was not checked or changed.')} />}
      {editor?.kind === 'remove' && <Removal entry={editor} busy={busy} onCancel={close}
        onConfirm={() => void mutate(() => removeInventory(editor.resource, editor.id), 'Profile removed.')} />}
      <section className="flex flex-col gap-3" aria-labelledby="registered-vps">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Heading level={3} size="base" id="registered-vps" tabIndex={-1}>VPS hosts</Heading>
          <Button type="button" startIcon={Plus} appearance="secondary" disabled={locked} onClick={event => open(event, { kind: 'host' })}>Add VPS</Button>
        </div>
        {!data.hosts.length ? <Card><Heading level={4} size="base">No VPS hosts yet</Heading><Text color="subtle">Add a VPS profile with an independently verified host fingerprint and a mounted SSH credential reference.</Text></Card> :
          <ul className="flex flex-col gap-2">{data.hosts.map(host => {
            const linked = data.domains.filter(domain => domain.hostId === host.id).length
            const preflight = hostResults[host.id]
            const enrolled = Boolean(host.credentialRef) && data.credentialRefs.includes(host.credentialRef)
            const probing = checking?.resource === 'hosts' && checking.id === host.id
            return <li key={host.id}><Card padding={4}>
              <div className="flex flex-wrap items-center gap-2">
                <Heading level={4} size="base" className="wrap-anywhere">{host.name}</Heading>
                <Badge>{roleLabel(host.role)}</Badge><Badge>{!enrolled ? 'Not enrolled' : preflight ? observationRecent(preflight.observedAt, now) ? 'SSH observed' : 'SSH check not current' : 'SSH not checked'}</Badge>
              </div>
              <Text color="subtle" className="wrap-anywhere">{host.sshUser}@{host.ip.includes(':') ? '[' + host.ip + ']' : host.ip}:{host.sshPort}</Text>
              <Text className="wrap-anywhere" size="sm">Host fingerprint: {host.hostKeyFingerprint}</Text>
              {preflight && <Card emphasis="subtle">
                <Heading level={5} size="base">Host preflight observations</Heading>
                <Text>Compose project: {preflight.project} · Free space: {Math.floor(preflight.freeBytes / 1048576).toLocaleString()} MiB</Text>
                <ul className="list-disc ps-5">{preflight.ports.map(port => <li key={port.protocol + ':' + port.port}>{port.protocol.toUpperCase()} {port.port}: {port.busy ? 'Busy on host' : 'Not observed in use'}</li>)}</ul>
                <Text size="sm" color="subtle">Checked {new Date(preflight.observedAt).toLocaleTimeString()}. A local bind observation does not prove that the port is reachable from outside.</Text>
              </Card>}
              {linked > 0 && <Text size="sm" color="subtle">Move or remove the {linked === 1 ? 'linked domain' : 'linked domains'} before removing this VPS.</Text>}
              <div className="flex flex-wrap gap-2">
                <Button type="button" appearance="secondary" disabled={locked} aria-label={'Edit ' + host.name} onClick={event => open(event, { kind: 'host', record: host })}>Edit</Button>
                <Button type="button" appearance="secondary" disabled={locked || !enrolled} aria-label={'Run SSH preflight for ' + host.name} onClick={() => void check('hosts', host.id)}>{probing ? 'Checking…' : 'Run SSH preflight'}</Button>
                <Button type="button" appearance="secondary" disabled={locked || linked > 0} aria-label={'Remove ' + host.name} onClick={event => open(event, { kind: 'remove', resource: 'hosts', id: host.id, label: host.name })}>Remove</Button>
              </div>
            </Card></li>
          })}</ul>}
      </section>
      <section className="flex flex-col gap-3" aria-labelledby="registered-domains">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Heading level={3} size="base" id="registered-domains" tabIndex={-1}>Domains</Heading>
          <Button type="button" startIcon={Plus} appearance="secondary" disabled={locked || !data.hosts.length} onClick={event => open(event, { kind: 'domain' })}>Add domain</Button>
        </div>
        {!data.domains.length ? <Card><Heading level={4} size="base">No domain profiles yet</Heading><Text color="subtle">{data.hosts.length ? 'Add each exact hostname and choose its provider and VPS.' : 'Add a VPS host first, then link a domain to it.'}</Text></Card> :
          <ul className="flex flex-col gap-2">{data.domains.map(domain => {
          const observed = dnsResults[domain.id]
          const probing = checking?.resource === 'domains' && checking.id === domain.id
          const checkingProvider = checking?.resource === 'provider' && checking.id === domain.id
          const providerResult = providerResults[domain.id]
          const name = domain.name + ' ' + domain.recordType
          const wildcard = domain.name.startsWith('*.')
          return <li key={domain.id}><Card padding={4}>
            <div className="flex flex-wrap items-center gap-2"><Heading level={4} size="base" className="wrap-anywhere">{domain.name}</Heading><Badge>{domain.recordType}</Badge><Badge>{providerLabel(domain.provider)}</Badge><Badge>{observed ? !observationRecent(observed.observedAt, now) ? 'DNS check not current' : observed.status === 'match' ? 'Expected answer observed' : 'Needs review' : 'DNS not checked'}</Badge></div>
            <Text color="subtle" className="wrap-anywhere">Linked VPS: {data.hosts.find(host => host.id === domain.hostId)?.name ?? 'Unavailable'} · Expected public IP: {domain.expectedIp}</Text>
            {wildcard && <Text color="subtle">{domain.provider === 'cloudflare' ?
              'Provider checks read the wildcard owner. Verify individual hostnames separately.' :
              'Review the wildcard owner in its provider dashboard. Verify individual hostnames separately.'}</Text>}
            {observed && <Card emphasis="subtle">
              <Heading level={5} size="base">{observed.status === 'match' ? 'Expected address returned' :
                observed.status === 'multiple' ? 'Multiple DNS answers returned' : observed.status === 'not_found' ? 'No DNS answer observed' : 'DNS answer differs from the expected address'}</Heading>
              <Text className="wrap-anywhere">Controller observed: {observed.answers.length ? observed.answers.join(', ') : 'No address'}. Expected: {observed.expectedIp}.</Text>
              <Text size="sm" color="subtle">Checked {new Date(observed.observedAt).toLocaleTimeString()}. This is the controller’s DNS view, not provider API verification or proof of a safe cutover. Cloudflare proxying can return edge IPs rather than the origin.</Text>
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
              <Text size="sm" color="subtle">Checked {new Date(providerResult.observedAt).toLocaleTimeString()}. Provider data is separate from public or authoritative DNS. It does not prove origin reachability or cutover readiness.</Text>
            </Card>}
            <div className="flex flex-wrap gap-2">
              <Button type="button" appearance="secondary" disabled={locked} aria-label={'Edit ' + name} onClick={event => open(event, { kind: 'domain', record: domain })}>Edit</Button>
              {!wildcard && <Button type="button" appearance="secondary" disabled={locked} aria-label={'Check DNS for ' + name} onClick={() => void check('domains', domain.id)}>{probing ? 'Checking…' : 'Check DNS'}</Button>}
              {(domain.provider === 'cloudflare' || (!wildcard && domain.provider !== 'manual')) && <Button type="button" appearance="secondary" disabled={locked} aria-label={'Check provider record for ' + name} onClick={() => void check('provider', domain.id)}>{checkingProvider ? 'Checking…' : 'Check provider record'}</Button>}
              <Button type="button" appearance="secondary" disabled={locked} aria-label={'Remove ' + name} onClick={event => open(event, { kind: 'remove', resource: 'domains', id: domain.id, label: name })}>Remove</Button>
            </div>
          </Card></li>})}</ul>}
      </section>
    </>}
  </section>
}
