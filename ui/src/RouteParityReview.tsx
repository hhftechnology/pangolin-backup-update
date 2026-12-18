import { useEffect, useRef, useState } from 'react'
import { exactDomain, literalAddress, type RehearsalDraft } from './hosts-dns-api'
import { Badge } from './yads/components/Badge'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Input } from './yads/components/Input/Input'
import { Heading, Text } from './yads/components/Text'

type MarkerStatus = 'not_checked' | 'not_verified' | 'verified'
type Marker = { hostname: string; path: string; source: MarkerStatus; destination: MarkerStatus }
type Endpoint = { ip: string; port: number }
type Report = {
  scope: string; source: Endpoint; destination: Endpoint; completedAt: string; results: Marker[];
}

const maxBytes = 16 * 1024
const maximumAge = 2 * 60 * 60 * 1000
const markerLabels: Record<MarkerStatus, string> = {
  not_checked: 'Not checked',
  not_verified: 'Not verified',
  verified: 'Marker matched in report',
}
const markerPath = /^\/[A-Za-z0-9_./-]{1,254}$/
const expectedFields = ['scopeDomain', 'sourceEndpoint', 'destinationEndpoint', 'rosterSha256',
  'completedAt', 'results', 'allListedMarkersVerified', 'canCutOver']

function object(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}
function endpoint(value: unknown): Endpoint | undefined {
  if (typeof value !== 'string' || value.length > 21) return undefined
  const [ip, port, extra] = value.split(':')
  if (extra !== undefined || ip === undefined || port === undefined || !literalAddress(ip) || !/^[1-9][0-9]{0,4}$/.test(port) || Number(port) > 65535) return undefined
  return { ip, port: Number(port) }
}
function inScope(name: string, scope: string) {
  return name === scope || name.endsWith('.' + scope)
}
function status(value: unknown): value is MarkerStatus {
  return typeof value === 'string' && Object.hasOwn(markerLabels, value)
}
function parseReport(value: unknown): Report {
  const invalid = new Error('Choose a valid JSON report from verify-route-parity (16 KiB maximum).')
  if (!object(value) || !Object.keys(value).every(field => expectedFields.includes(field)) ||
    value.canCutOver !== false || typeof value.scopeDomain !== 'string' || !exactDomain(value.scopeDomain) ||
    typeof value.rosterSha256 !== 'string' || !/^[0-9a-f]{64}$/.test(value.rosterSha256) ||
    typeof value.completedAt !== 'string' || !/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/.test(value.completedAt) ||
    !Number.isFinite(Date.parse(value.completedAt)) || !Array.isArray(value.results) ||
    value.results.length < 1 || value.results.length > 8) throw invalid
  const source = endpoint(value.sourceEndpoint)
  const destination = endpoint(value.destinationEndpoint)
  if (!source || !destination || (source.ip === destination.ip && source.port === destination.port)) throw invalid
  const seen = new Set<string>()
  const scope = value.scopeDomain
  const results = value.results.map((row: unknown): Marker => {
    if (!object(row) || !Object.keys(row).every(name => ['hostname', 'path', 'source', 'destination'].includes(name)) ||
      typeof row.hostname !== 'string' || !exactDomain(row.hostname) || !inScope(row.hostname, scope) ||
      typeof row.path !== 'string' || !markerPath.test(row.path) ||
      row.path.slice(1).split('/').some(part => !part || part === '.' || part === '..') ||
      !status(row.source) || !status(row.destination)) throw invalid
    const key = row.hostname + row.path
    if (seen.has(key)) throw invalid
    seen.add(key)
    return { hostname: row.hostname, path: row.path, source: row.source, destination: row.destination }
  })
  if (value.allListedMarkersVerified !== results.every(row => row.source === 'verified' && row.destination === 'verified')) throw invalid
  return { scope, source, destination, completedAt: value.completedAt, results }
}

function matchDraft(report: Report, draft: RehearsalDraft, now: number) {
  const configured = draft.records.filter(record => record.recordType === 'A')
  const exact = configured.map(row => row.name).filter(name => exactDomain(name))
  const wildcards = configured.map(row => row.name).filter(name => name.startsWith('*.') && exactDomain(name.slice(2)))
  const sourceIPs = new Set(configured.map(row => row.sourceIp))
  const problems: string[] = []
  const age = now - Date.parse(report.completedAt)
  if (age < -60_000 || age >= maximumAge) problems.push('The report is expired or dated in the future. Run it again.')
  if (sourceIPs.size !== 1 || !sourceIPs.has(report.source.ip)) problems.push('The report does not match one unambiguous current source IPv4 in this draft.')
  if (report.destination.ip !== draft.selection.destinationIpv4) problems.push('The report destination IPv4 does not match the saved draft.')
  if (report.source.port !== 443 || report.destination.port !== 443) problems.push('The report did not check HTTPS port 443 on both addresses.')
  if (configured.some(row => !inScope(row.name.startsWith('*.') ? row.name.slice(2) : row.name, report.scope)) ||
    report.results.some(row => !exact.includes(row.hostname) && !wildcards.some(name => row.hostname.endsWith('.' + name.slice(2))))) {
    problems.push('The report includes routes outside this selection or its scope does not cover the selected records.')
  }
  const untested = exact.filter(name => !report.results.some(row => row.hostname === name))
  return { problems, untested, wildcards }
}

export function RouteParityReview({ draft }: { draft: RehearsalDraft }) {
  const [report, setReport] = useState<Report>()
  const [problem, setProblem] = useState('')
  const [now, setNow] = useState(Date.now)
  const sequence = useRef(0)
  const fileInput = useRef<HTMLInputElement>(null)
  useEffect(() => {
    if (!report) return
    const timer = window.setInterval(() => setNow(Date.now()), 15_000)
    return () => window.clearInterval(timer)
  }, [report])

  async function select(file?: File) {
    const current = ++sequence.current
    setReport(undefined)
    setProblem('')
    if (!file) return
    try {
      if (!file.size || file.size > maxBytes) throw new Error()
      const value: unknown = JSON.parse(await file.text())
      const next = parseReport(value)
      if (current === sequence.current) {
        setNow(Date.now())
        setReport(next)
      }
    } catch {
      if (current === sequence.current) setProblem('Choose a valid JSON report from verify-route-parity (16 KiB maximum).')
    }
  }

  const fit = report ? matchDraft(report, draft, now) : undefined
  return <section aria-labelledby="route-parity-review">
    <Card padding={4} className="gap-3 sm:p-6">
      <Heading id="route-parity-review" level={3} size="lg">Review route parity</Heading>
      <Text color="subtle">Compare a local operator report with this saved draft. The file stays in this browser. It is not signed evidence or approval to move traffic.</Text>
      <label htmlFor="route-parity-file">Route parity JSON report</label>
      <Input ref={fileInput} type="file" id="route-parity-file" accept=".json,application/json" className="w-full min-w-0 overflow-hidden"
        onChange={event => { void select(event.currentTarget.files?.[0]) }} />
      {report && <div><Button type="button" appearance="secondary" onClick={() => {
        void select()
        if (fileInput.current) fileInput.current.value = ''
      }}>Clear report</Button></div>}
      {problem && <Banner type="warning" title={problem} />}
      {report && fit && <div role="status" aria-label="Route parity report review" className="flex min-w-0 flex-col gap-2">
        <div><Badge>{fit.problems.length ? 'Not comparable with the current draft' : 'Report matches this draft’s endpoints'}</Badge></div>
        {fit.problems.length > 0 && <ul className="list-disc ps-5">{fit.problems.map(item => <li key={item}><Text>{item}</Text></li>)}</ul>}
        {fit.problems.length === 0 && <>
          <Text color="subtle">The report lists these specific markers. Nothing on the VPSs or in DNS was checked by this screen.</Text>
          <ul className="flex min-w-0 flex-col gap-2">
            {report.results.map(row => <li key={row.hostname + row.path} className="min-w-0 wrap-anywhere">
              <Text weight="semibold">{row.hostname}{row.path}</Text>
              <Text>Source: {markerLabels[row.source]}. Destination: {markerLabels[row.destination]}.</Text>
            </li>)}
          </ul>
        </>}
        {fit.untested.length > 0 && <Text className="wrap-anywhere">Exact records without a listed marker: {fit.untested.join(', ')}.</Text>}
        {fit.wildcards.length > 0 && <Text className="wrap-anywhere">Wildcard coverage remains unproven: {fit.wildcards.join(', ')}. Listed hostnames are samples only.</Text>}
      </div>}
    </Card>
  </section>
}
