import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Link } from './yads/components/Link'
import { Heading, Text } from './yads/components/Text'
import { focusRing } from './yads/lib/focus'
import { InventoryError, readInventory, readRehearsal, saveRehearsal, type Inventory, type RehearsalDraft } from './hosts-dns-api'

const blockerText: Readonly<Record<string, string>> = {
  source_and_destination_preflight_required: 'Verify both SSH identities and the destination’s capacity and port ownership.',
  authoritative_dns_required: 'Verify live DNS delegation and the current records before planning a change.',
  verified_restore_required: 'Restore and verify the application, certificates, routes, Newt and enabled protection in an isolated lab.',
  cutover_not_available: 'This draft cannot execute a cutover.',
  destination_address_family_missing: 'The destination has no saved address for at least one selected record family.',
  record_already_points_to_candidate: 'At least one selected record already points to the candidate address.',
  manual_dns_record: 'At least one selected record requires manual DNS review.',
  sibling_address_record_not_selected: 'A selected hostname has another address family outside this draft.',
}
const controlClass = 'min-h-10 w-full min-w-0 rounded-input border border-input-border bg-input-background px-2 ' + focusRing.join(' ')

export function Rehearsal() {
  const [generation, setGeneration] = useState(0)
  const [inventory, setInventory] = useState<Inventory>()
  const [draft, setDraft] = useState<RehearsalDraft | null>(null)
  const [source, setSource] = useState(0)
  const [destination, setDestination] = useState(0)
  const [ids, setIds] = useState<number[]>([])
  const [busy, setBusy] = useState(false)
  const [conflict, setConflict] = useState(false)
  const [problem, setProblem] = useState('')
  const [loadError, setLoadError] = useState(false)
  const result = useRef<HTMLHeadingElement>(null)

  useEffect(() => {
    const controller = new AbortController()
    Promise.all([readInventory(controller.signal), readRehearsal(controller.signal)]).then(([next, prior]) => {
      if (controller.signal.aborted) return
      setInventory(next)
      setDraft(prior)
      setSource(next.hosts.find(h => h.id === prior?.selection.sourceId && h.role !== 'destination')?.id ?? 0)
      setDestination(next.hosts.find(h => h.id === prior?.selection.destinationId && h.role !== 'source')?.id ?? 0)
      setIds(next.domains.filter(d => d.hostId === prior?.selection.sourceId && prior.selection.domainIds.includes(d.id)).map(d => d.id))
    }, () => { if (!controller.signal.aborted) setLoadError(true) })
    return () => controller.abort()
  }, [generation])

  function reload() {
    setLoadError(false)
    setInventory(undefined)
    setConflict(false)
    setProblem('')
    setGeneration(value => value + 1)
  }

  const selectedSource = inventory?.hosts.find(h => h.id === source)
  const sourceOptions = inventory?.hosts.filter(h => h.role !== 'destination') ?? []
  const destinationOptions = inventory?.hosts.filter(h => h.role !== 'source' && h.id !== source &&
    h.ip !== selectedSource?.ip && h.hostKeyFingerprint !== selectedSource?.hostKeyFingerprint) ?? []
  const records = inventory?.domains.filter(d => d.hostId === source) ?? []

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy || conflict || !selectedSource || !destinationOptions.some(h => h.id === destination) || ids.length === 0) return
    setBusy(true)
    setProblem('')
    try {
      const saved = await saveRehearsal({ expectedRevision: draft?.revision ?? 0, sourceId: source, destinationId: destination, domainIds: ids })
      setDraft(saved)
      requestAnimationFrame(() => result.current?.focus())
    } catch (err) {
      if (err instanceof InventoryError && err.status === 409) setConflict(true)
      setProblem(err instanceof InventoryError ? err.message : 'Could not save the draft. Reload before trying again.')
      if (!(err instanceof InventoryError)) setConflict(true)
    } finally {
      setBusy(false)
    }
  }

  return <div className="flex max-w-240 flex-col gap-4">
    <Card padding={4} className="gap-2 sm:p-6">
      <Heading level={2} size="xl">Plan a VPS rehearsal</Heading>
      <Text color="subtle">Choose the exact machines and DNS records to review. Saving a draft never contacts a VPS or changes DNS.</Text>
      <div><Link href="#hosts">Manage hosts and domains</Link></div>
    </Card>
    {loadError ? <Card className="gap-3">
      <Banner type="danger" title="Couldn’t load the rehearsal workspace" />
      <div><Button onClick={reload}>Retry</Button></div>
    </Card> : !inventory ? <Text role="status">Loading rehearsal workspace…</Text> : <>
      <Card padding={4} className="sm:p-6">
        <form className="flex flex-col gap-4" aria-labelledby="rehearsal-selection-title" onSubmit={submit}>
          <Heading id="rehearsal-selection-title" level={3} size="lg">Choose what to rehearse</Heading>
          <div className="grid gap-3 sm:grid-cols-2">
            <label className="flex min-w-0 flex-col gap-1">
              <Text render={<span />} weight="semibold">Source VPS</Text>
              <select className={controlClass} value={source} disabled={busy} onChange={event => {
                setSource(Number(event.target.value)); setDestination(0); setIds([])
              }}>
                <option value={0}>Choose source…</option>
                {sourceOptions.map(h => <option key={h.id} value={h.id}>{h.name} · {h.ip}</option>)}
              </select>
            </label>
            <label className="flex min-w-0 flex-col gap-1">
              <Text render={<span />} weight="semibold">Destination VPS</Text>
              <select className={controlClass} value={destinationOptions.some(h => h.id === destination) ? destination : 0}
                disabled={busy || !source} onChange={event => setDestination(Number(event.target.value))}>
                <option value={0}>Choose destination…</option>
                {destinationOptions.map(h => <option key={h.id} value={h.id}>{h.name} · {h.ip}</option>)}
              </select>
            </label>
          </div>
          <fieldset className="min-w-0" disabled={busy}>
            <legend><Text render={<span />} weight="semibold">Source DNS records</Text></legend>
            {!records.length ? <Text color="subtle">{source ? 'No DNS records are mapped to this source.' : 'Choose a source to see its DNS records.'}</Text> :
              <ul className="grid gap-2 pt-2 sm:grid-cols-2">
                {records.map(d => <li key={d.id} className="min-w-0">
                  <label className="flex min-h-10 items-start gap-2 rounded-input border border-input-border p-2">
                    <input type="checkbox" className={'mt-1 shrink-0 ' + focusRing.join(' ')} checked={ids.includes(d.id)}
                      onChange={event => { const checked = event.target.checked; setIds(prev => checked ? [...prev, d.id] : prev.filter(id => id !== d.id)) }} />
                    <Text render={<span />} className="wrap-anywhere">{d.name} · {d.recordType}</Text>
                  </label>
                </li>)}
              </ul>}
          </fieldset>
          {problem && <Banner type="danger" title={problem} />}
          <div className="flex flex-wrap items-center gap-3">
            <Button type="submit" disabled={busy || conflict || !source || !destinationOptions.some(h => h.id === destination) || !ids.length}>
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
        <Text className="wrap-anywhere">{draft.source.name} → {draft.destination.name} · Revision {draft.revision}</Text>
        <ul className="flex flex-col gap-2">
          {draft.records.map(d => <li key={d.id} className="wrap-anywhere">
            <Text weight="semibold">{d.name} · {d.recordType}</Text>
            <Text color="subtle">{d.sourceIp} → {d.destinationIp ?? 'No candidate address'} · {d.provider}</Text>
          </li>)}
        </ul>
        <Heading level={4} size="base">Still required before a cutover</Heading>
        <ul className="list-disc space-y-1 ps-5">
          {draft.blockers.map(code => <li key={code}>{Object.hasOwn(blockerText, code) ? blockerText[code] : 'This controller reported an additional unverified check.'}</li>)}
        </ul>
      </Card>}
    </>}
  </div>
}
