import { useEffect, useRef, useState } from 'react'
import { InventoryError, observationRecent, observeRehearsalHosts, type HostPreflight } from './hosts-dns-api'
import { formatDateTime } from './format'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Heading, Text } from './yads/components/Text'

function HostReport({ title, report }: { title: string; report: HostPreflight }) {
  const bytes = new Intl.NumberFormat(undefined, { maximumFractionDigits: 1 })
  const busy = report.ports.filter(port => port.busy)
  const unknownForwarding = report.ports.filter(port => port.state === 'unknown_forwarding')
  return <div className="min-w-0">
    <Heading level={4} size="base">{title}</Heading>
    <Text className="wrap-anywhere">Compose project: {report.project} · {bytes.format(report.freeBytes / 2 ** 30)} GiB free</Text>
    <Text>{busy.length ? 'Occupied listeners: ' + busy.map(port => port.protocol.toUpperCase() + ' ' + port.port).join(', ')
      : 'No occupied listeners reported for the checked ports.'}</Text>
    {unknownForwarding.length > 0 && (
      <Text color="subtle">Forwarding / NAT could not be inspected cleanly on: {unknownForwarding.map(port => port.protocol.toUpperCase() + ' ' + port.port).join(', ')}.</Text>
    )}
    <Text color="subtle">Checked {formatDateTime(report.observedAt)} · {report.ports.length} listeners sampled</Text>
  </div>
}

export function RehearsalPreflight({ revision }: { revision: number }) {
  const request = useRef<AbortController | null>(null)
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState('')
  const [report, setReport] = useState<Awaited<ReturnType<typeof observeRehearsalHosts>>>()
  const [now, setNow] = useState(Date.now)
  useEffect(() => () => request.current?.abort(), [])
  useEffect(() => {
    if (!report) return
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(timer)
  }, [report])

  async function check() {
    if (request.current) return
    const controller = new AbortController()
    request.current = controller
    setBusy(true)
    setReport(undefined)
    setFailure('')
    try {
      const next = await observeRehearsalHosts(revision, controller.signal)
      if (!controller.signal.aborted) {
        setReport(next)
        setNow(Date.now())
      }
    } catch (err) {
      if (!controller.signal.aborted) setFailure(err instanceof InventoryError ? err.message : 'Could not complete both host checks. Try again.')
    } finally {
      if (!controller.signal.aborted) setBusy(false)
      request.current = null
    }
  }

  const recent = report && observationRecent(report.source.observedAt, now) && observationRecent(report.destination.observedAt, now)
  return <Card padding={4} className="gap-3 sm:p-6">
    <Heading level={3} size="lg">Check both VPSs</Heading>
    <Text color="subtle">Read-only SSH checks for draft revision {revision}. A report shows free space and occupied ports, not who owns them or whether HTTPS routes work. It does not approve a cutover.</Text>
    <div><Button type="button" appearance="secondary" disabled={busy} onClick={() => { void check() }}>{busy ? 'Checking both VPSs…' : 'Run host preflight'}</Button></div>
    {busy && <Text role="status">Reading the enrolled source and destination.</Text>}
    {failure && <Banner type="warning" title={failure} />}
    {report && <div role="status" className="flex flex-col gap-3">
      {recent ? <><HostReport title="Source observation" report={report.source} /><HostReport title="Destination observation" report={report.destination} /></>
        : <Text>These observations expired. Run preflight again.</Text>}
    </div>}
  </Card>
}
