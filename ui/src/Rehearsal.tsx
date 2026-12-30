import { useEffect, useRef, useState, type FormEvent } from 'react'
import { formatDateTime } from './format'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Checkbox } from './yads/components/Checkbox'
import { Field } from './yads/components/Field/Field'
import { Link } from './yads/components/Link'
import { Input } from './yads/components/Input/Input'
import { Select } from './yads/components/Select'
import { Skeleton } from './yads/components/Skeleton'
import { Heading, Text } from './yads/components/Text'
import { RehearsalRecovery } from './RehearsalRecovery'
import { RehearsalPreflight } from './RehearsalPreflight'
import { MigrationGateReview } from './MigrationGateReview'
import { TaskLinks } from './TaskLinks'
import { MigrationSetup } from './MigrationSetup'
import { RouteParityReview } from './RouteParityReview'
import { InventoryError, literalAddress, observationRecent, observeDNS, readInventory, readRehearsal, readRehearsalWithModes, saveRehearsal, type DNSObservation, type Inventory, type MoveModeName, type RehearsalDraft } from './hosts-dns-api'
import { MoveModePicker } from './MoveModes'

const blockerText: Readonly<Record<string, string>> = {
  source_and_destination_preflight_required: 'Verify both SSH identities and the destination’s capacity and port ownership.',
  authoritative_dns_required: 'Verify live DNS delegation and the current records before planning a change.',
  verified_restore_required: 'Restore and verify the application, certificates, routes, Newt and enabled protection in an isolated lab.',
  cutover_not_available: 'Review the saved migration before starting a live move.',
  record_already_points_to_candidate: 'At least one selected record already points to the candidate address.',
  manual_dns_record: 'Porkbun and other providers are check-only. Pick an assisted or manual move to change them yourself.',
  sibling_address_record_not_selected: 'An AAAA record stays unchanged. IPv6 clients may still reach the old host; review it before cutover.',
  manual_move_selected: 'This move is set to Manual. The controller won\'t run it; follow the steps under Migration outcome.',
  move_mode_not_offered: 'This controller no longer offers the saved move mode. Choose another mode and save the draft again.',
}

export function Rehearsal() {
  const [generation, setGeneration] = useState(0)
  const [inventory, setInventory] = useState<Inventory>()
  const [draft, setDraft] = useState<RehearsalDraft | null>(null)
  const [source, setSource] = useState(0)
  const [destination, setDestination] = useState(0)
  const [ids, setIds] = useState<number[]>([])
  const [ipv4, setIPv4] = useState('')
  const [mode, setMode] = useState<MoveModeName>('automatic')
  const [modes, setModes] = useState<MoveModeName[]>(['automatic'])
  const [checking, setChecking] = useState<number>()
  const [checkError, setCheckError] = useState('')
  const [observations, setObservations] = useState<Record<number, DNSObservation>>({})
  const [now, setNow] = useState(Date.now)
  const hasObservations = Object.keys(observations).length > 0
  useEffect(() => {
    if (!hasObservations) return
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [hasObservations])
  const [busy, setBusy] = useState(false)
  const [conflict, setConflict] = useState(false)
  const [problem, setProblem] = useState('')
  const [loadError, setLoadError] = useState(false)
  const result = useRef<HTMLHeadingElement>(null)
  const focusSaved = useRef(false)
  useEffect(() => {
    if (draft && focusSaved.current) {
      focusSaved.current = false
      result.current?.focus()
    }
  }, [draft])

  useEffect(() => {
    const controller = new AbortController()
    Promise.all([readInventory(controller.signal), readRehearsalWithModes(controller.signal)]).then(([next, { draft: prior, modes: offered }]) => {
      if (controller.signal.aborted) return
      setInventory(next)
      setDraft(prior)
      setModes(offered)
      const saved = prior?.selection.moveMode ?? 'automatic'
      setMode(offered.includes(saved) ? saved : offered[0] ?? 'automatic')
      setSource(next.hosts.find(h => h.id === prior?.selection.sourceId && h.role !== 'destination')?.id ?? 0)
      setDestination(next.hosts.find(h => h.id === prior?.selection.destinationId && h.role !== 'source')?.id ?? 0)
      setIPv4(prior?.selection.destinationIpv4 ?? '')
      setIds(next.domains.filter(d => d.recordType === 'A' && d.hostId === prior?.selection.sourceId && prior.selection.domainIds.includes(d.id)).map(d => d.id))
    }, () => { if (!controller.signal.aborted) setLoadError(true) })
    return () => controller.abort()
  }, [generation])

  function reload() {
    setLoadError(false)
    setInventory(undefined)
    setConflict(false)
    setProblem('')
    setCheckError('')
    setObservations({})
    setGeneration(value => value + 1)
  }

  const selectedSource = inventory?.hosts.find(h => h.id === source)
  const sourceOptions = inventory?.hosts.filter(h => h.role !== 'destination') ?? []
  const destinationOptions = inventory?.hosts.filter(h => h.role !== 'source' && h.id !== source &&
    h.ip !== selectedSource?.ip && h.hostKeyFingerprint !== selectedSource?.hostKeyFingerprint) ?? []
  const records = inventory?.domains.filter(d => d.hostId === source && d.recordType === 'A') ?? []
  const targetValid = literalAddress(ipv4.trim()) && !ipv4.includes(':')
  const savedSelectionVisible = !!draft && !draft.stale && !busy && !conflict && source === draft.selection.sourceId &&
    destination === draft.selection.destinationId && ipv4.trim() === draft.selection.destinationIpv4 &&
    ids.length === draft.selection.domainIds.length && ids.every(id => draft.selection.domainIds.includes(id)) &&
    mode === (draft.selection.moveMode ?? 'automatic')
  const showDNSEvidence = (id: number) => {
    const evidence = observations[id]
    if (!evidence) return null
    if (!observationRecent(evidence.observedAt, now)) return <Text color="subtle">DNS check not current. Run it again for a current result.</Text>
    const message = evidence.status === 'match' ? 'Current source IPv4 observed' :
      evidence.status === 'multiple' ? 'Multiple addresses returned' :
      evidence.status === 'not_found' ? 'No A answer returned' : 'A answer differs from the expected source IPv4'
    return <Text color="subtle">{message} · {formatDateTime(evidence.observedAt)}</Text>
  }

  async function checkDNS(id: number) {
    if (!draft || draft.stale || checking !== undefined || busy) return
    setChecking(id)
    setCheckError('')
    setObservations(previous => { const next = { ...previous }; delete next[id]; return next })
    try {
      const before = await readRehearsal(AbortSignal.timeout(8000))
      if (!before || before.stale || before.revision !== draft.revision) {
        throw new Error('The draft changed. Reload it before checking DNS.')
      }
      const evidence = await observeDNS(id)
      const after = await readRehearsal(AbortSignal.timeout(8000))
      if (!after || after.stale || after.revision !== draft.revision) {
        throw new Error('The draft changed during this check. Reload it before relying on a result.')
      }
      setNow(Date.parse(evidence.observedAt) || 0)
      setObservations(previous => ({ ...previous, [id]: evidence }))
    } catch (err) {
      setCheckError(err instanceof Error ? err.message : 'Could not complete the optional DNS check.')
    } finally {
      setChecking(undefined)
    }
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy || checking !== undefined || conflict || !targetValid || !selectedSource || !destinationOptions.some(h => h.id === destination) || ids.length === 0) return
    setBusy(true)
    setProblem('')
    try {
      const saved = await saveRehearsal({ expectedRevision: draft?.revision ?? 0, sourceId: source, destinationId: destination, domainIds: ids, destinationIpv4: ipv4.trim(), moveMode: mode })
      focusSaved.current = true
      setDraft(saved)
      setObservations({})
      setCheckError('')
    } catch (err) {
      if (err instanceof InventoryError && err.status === 409) setConflict(true)
      setProblem(err instanceof InventoryError ? err.message : 'Could not save the draft. Reload before trying again.')
      if (!(err instanceof InventoryError)) setConflict(true)
    } finally {
      setBusy(false)
    }
  }

  const missingReasons: string[] = []
  if (!source) missingReasons.push('select a source VPS')
  if (!destinationOptions.some(h => h.id === destination)) missingReasons.push('select a destination VPS')
  if (!targetValid) missingReasons.push('enter a public IPv4 address')
  if (!ids.length) missingReasons.push('check at least one A record')

  return <div className="flex flex-col gap-4">
    <Card padding={4} className="gap-3 sm:p-6">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <Heading level={2} size="xl">Plan a VPS migration</Heading>
        <Link href="#hosts">Manage hosts and domains</Link>
      </div>
      <Text color="subtle">Choose two hosts and all source A records. Save the draft and review it before starting a live move. Pick how the move runs: automatic, assisted or manual. Saving a draft never contacts a VPS or changes DNS.</Text>
      <TaskLinks label="Migration steps" tasks={[
        { label: '1. Set up hosts', href: '#hosts/vps' },
        { label: '2. Map domains', href: '#hosts/domains' },
        { label: '3. Plan move', target: 'rehearsal-selection-title', disabled: !inventory || !!loadError },
        { label: '4. Verify recovery', target: 'rehearsal-checks', disabled: !savedSelectionVisible },
        { label: '5. Review & move', target: 'migration-outcome', disabled: !savedSelectionVisible },
      ]} />
      <Text role="status" color="subtle">{draft?.stale || conflict ? 'The saved plan is outdated. Review the latest profiles before saving again.'
        : savedSelectionVisible ? 'Revision ' + draft?.revision + ' saved. Run checks and review the outcome before making any change.'
        : 'Save a draft to unlock verification and outcome review. No traffic will move.'}</Text>
    </Card>
    {loadError ? <Card padding={4} className="gap-3 sm:p-6">
      <Banner type="danger" title="Couldn’t load the rehearsal workspace" />
      <div><Button onClick={reload}>Retry</Button></div>
    </Card> : !inventory ? <Card padding={4} className="gap-3 sm:p-6" role="status">
      <span className="sr-only">Loading rehearsal workspace…</span>
      <Skeleton className="h-6 w-48 max-w-full" />
      <Skeleton className="h-10 w-full" />
    </Card> : <>
      <MigrationSetup key={generation + ':' + source + ':' + destination} source={selectedSource}
        destination={destinationOptions.find(host => host.id === destination)} mountedKeyHosts={inventory.mountedKeyHosts} mapped={records.length} />
      <Card padding={4} className="gap-3 sm:p-6">
        <form className="flex flex-col gap-4" aria-labelledby="rehearsal-selection-title" onSubmit={submit}>
          <Heading id="rehearsal-selection-title" tabIndex={-1} className="scroll-mt-4" level={3} size="lg">Choose the hosts and records</Heading>
          <div className="grid gap-3 sm:grid-cols-2">
            <Field label="Source VPS" nativeLabel={false} className="min-w-0" disabled={busy || !sourceOptions.length}>
              <Select placeholder="Choose source…" value={source || null} onValueChange={value => {
                setSource(Number(value)); setDestination(0); setIPv4(''); setIds([])
              }}>
                {sourceOptions.map(h => <Select.Item className="wrap-anywhere" key={h.id} value={h.id}>{h.name} · {h.ip}</Select.Item>)}
              </Select>
            </Field>
            <Field label="Destination VPS" nativeLabel={false} className="min-w-0" disabled={busy || !source || !destinationOptions.length}>
              <Select placeholder="Choose destination…" value={destinationOptions.some(h => h.id === destination) ? destination : null}
                onValueChange={value => { setDestination(Number(value)); setIPv4('') }}>
                {destinationOptions.map(h => <Select.Item className="wrap-anywhere" key={h.id} value={h.id}>{h.name} · {h.ip}</Select.Item>)}
              </Select>
            </Field>
          </div>
          {(!sourceOptions.length || !destinationOptions.length) && <Text color="subtle">
            You need a source and a destination with different IP addresses and SSH fingerprints. <Link href="#hosts/vps">Review VPS hosts</Link>
          </Text>}
          <Field label="Destination public IPv4" description="Enter the public address that serves Pangolin, not its SSH or Tailnet address.">
            <Input value={ipv4} maxLength={15} inputMode="decimal" spellCheck={false} autoComplete="off" disabled={busy}
              onChange={event => setIPv4(event.target.value)} />
          </Field>
          <fieldset className="min-w-0" disabled={busy}>
            <legend><Text render={<span />} weight="semibold">Existing A records</Text></legend>
            {!records.length ? <Text color="subtle">{source ? <>No A records are mapped to this source. <Link href="#hosts/domains">Map domains</Link></> : 'Choose a source to see its existing A records.'}</Text> :
              <ul className="grid gap-2 pt-2 sm:grid-cols-2">
                {records.map(d => <li key={d.id} className="min-w-0">
                  <Checkbox inContainer className="wrap-anywhere" label={d.name + ' · ' + d.recordType}
                    disabled={busy} checked={ids.includes(d.id)}
                    onCheckedChange={checked => setIds(prev => checked ? [...prev, d.id] : prev.filter(id => id !== d.id))} />
                </li>)}
              </ul>}
          </fieldset>
          <MoveModePicker modes={modes} value={mode} disabled={busy} onChange={setMode} />
          {problem && <Banner type="danger" title={problem} />}
          {missingReasons.length > 0 && !conflict && (
            <Text size="sm" color="subtle">
              Before saving a draft: {missingReasons.join(', ')}.
            </Text>
          )}
          <div className="flex flex-wrap items-center gap-3">
            <Button type="submit" disabled={busy || checking !== undefined || !targetValid || conflict || !source || !destinationOptions.some(h => h.id === destination) || !ids.length}>
              {busy ? 'Saving…' : 'Save rehearsal draft'}
            </Button>
            {conflict && <Button type="button" appearance="secondary" onClick={reload}>Reload draft</Button>}
          </div>
        </form>
      </Card>
      {draft && <Card padding={4} className="gap-3 sm:p-6">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <Heading level={3} size="lg" ref={result} tabIndex={-1}>Saved draft</Heading>
          <Badge>{draft.stale ? 'Inventory changed' : 'Draft only'}</Badge>
        </div>
        {draft.stale && <Banner type="warning" title="Inventory changed after this draft was saved">Review the current selections and save a new revision before relying on it.</Banner>}
        <Text className="wrap-anywhere">{draft.source.name} → {draft.destination.name} · Revision {draft.revision} · {(draft.selection.moveMode ?? 'automatic') === 'automatic' ? 'Automatic' : draft.selection.moveMode === 'assisted' ? 'Assisted' : 'Manual'} move</Text>
        <Text color="subtle">Optional DNS check: observe the current public A answer. This does not change any record or prove cutover readiness.</Text>
        {checkError && <Banner type="warning" title={checkError} />}
        <ul className="flex flex-col gap-2">
          {draft.records.map(d => <li key={d.id} className="flex flex-wrap items-start justify-between gap-2 wrap-anywhere">
            <div className="min-w-0">
              <Text weight="semibold">{d.name} · {d.recordType}</Text>
              <Text color="subtle">{d.sourceIp} → {d.recordType === 'A' && !draft.stale ? d.destinationIp ?? 'No change' : 'Unchanged'} · {d.provider}</Text>
              {showDNSEvidence(d.id)}
            </div>
            {d.recordType === 'A' && d.name.startsWith('*.') && <Text color="subtle">Review the wildcard owner in Hosts &amp; DNS. This is not a check of every hostname.</Text>}
            {d.recordType === 'A' && !draft.stale && !d.name.startsWith('*.') && <Button type="button" appearance="secondary"
              aria-label={'Check A record for ' + d.name} disabled={checking !== undefined || busy}
              onClick={() => { void checkDNS(d.id) }}>{checking === d.id ? 'Checking…' : 'Check A record'}</Button>}
          </li>)}
        </ul>
        <Heading level={4} size="base">Still required before a cutover</Heading>
        <ul className="list-disc space-y-1 ps-5">
          {draft.blockers.map(code => <li key={code}>{Object.hasOwn(blockerText, code) ? blockerText[code] : 'This controller reported an additional unverified check.'}</li>)}
        </ul>
      </Card>}
      {draft && savedSelectionVisible && <div key={draft.revision} className="flex flex-col gap-4">
        <Heading id="rehearsal-checks" tabIndex={-1} className="scroll-mt-4" level={3} size="lg">Verify the saved plan</Heading>
        <RehearsalPreflight revision={draft.revision} />
        <RehearsalRecovery draft={draft} onAttached={setDraft} />
        <RouteParityReview draft={draft} />
        <MigrationGateReview key={draft.revision + ':' + (draft.recoveryReference?.stageReviewSha256 ?? '')} draft={draft} />
      </div>}
    </>}
  </div>
}
