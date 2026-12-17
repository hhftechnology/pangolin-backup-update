import { PangolinUpdate } from './PangolinUpdate'
import { useEffect, useState } from 'react'
import { Card, ClickableCard } from './yads/components/Card'
import { Badge } from './yads/components/Badge'
import { Link } from './yads/components/Link'
import { Skeleton } from './yads/components/Skeleton'
import { Heading, Text } from './yads/components/Text'
import { readInventory, type Inventory } from './hosts-dns-api'

export function DashboardSetup() {
  const [inventory, setInventory] = useState<Inventory>()
  const [unavailable, setUnavailable] = useState(false)

  useEffect(() => {
    const controller = new AbortController()
    readInventory(controller.signal).then(
      value => { if (!controller.signal.aborted) setInventory(value) },
      () => { if (!controller.signal.aborted) setUnavailable(true) },
    )
    return () => controller.abort()
  }, [])

  const hosts = inventory?.hosts.length
  const domains = inventory?.domains.length
  const eligibleSources = inventory?.hosts.filter(source => source.role !== 'destination' &&
    inventory.hosts.some(destination => destination.role !== 'source' && destination.id !== source.id &&
      destination.ip !== source.ip && destination.hostKeyFingerprint !== source.hostKeyFingerprint)) ?? []
  const hasSourceDomains = inventory?.domains.some(domain => eligibleSources.some(source => source.id === domain.hostId))
  const entry = eligibleSources.length === 0
    ? { href: '#hosts/vps', label: 'Manage VPS hosts' }
    : !hasSourceDomains ? { href: '#hosts/domains', label: 'Map domains' }
      : { href: '#rehearsal', label: 'Plan a rehearsal' }
  const steps = [
    { title: 'Register a VPS', description: 'Save its address, role and independently verified SSH fingerprint.', href: '#hosts/vps', count: hosts, action: 'VPS hosts' },
    { title: 'Map the domains', description: 'Link each hostname and address family to the correct VPS.', href: '#hosts/domains', count: domains, action: 'Domains' },
  ] as const

  return <>
    <section aria-labelledby="workspace-heading">
      <Card padding={4} className="gap-4 sm:p-6">
        <div className="flex flex-col gap-2">
          <Heading level={2} size="2xl" id="workspace-heading">Pangolin Backup &amp; Move</Heading>
          <Text color="subtle" className="max-w-140">Prepare your hosts and domain mappings before a backup, restore or VPS move.</Text>
        </div>
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
          <ClickableCard href={entry.href} padding={2} className="w-auto min-h-10 justify-center">
            <Text weight="semibold" render={<span />}>{entry.label}</Text>
          </ClickableCard>
          <Link href="#activity">View activity</Link>
          <Link href="#settings">Controller settings</Link>
        </div>
      </Card>
    </section>
    <section aria-labelledby="setup-heading">
      <Card padding={4} className="gap-4 sm:p-6">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="flex flex-col gap-1">
            <Heading level={2} size="lg" id="setup-heading">Workspace setup</Heading>
            <Text color="subtle">Saved profiles are not proof of SSH access or DNS readiness.</Text>
          </div>
          <Link href="#hosts">Open Hosts &amp; DNS</Link>
        </div>
        <ul className="grid gap-3 sm:grid-cols-2">
          {steps.map(step => <li key={step.href}>
            <Card emphasis="subtle" padding={4} className="h-full gap-3">
              <div className="flex flex-wrap items-start justify-between gap-2">
                <Heading level={3} size="base">{step.title}</Heading>
                {step.count !== undefined ? <Badge>{step.count} saved</Badge> :
                  unavailable ? <Badge>Unavailable</Badge> : <Skeleton aria-hidden="true" className="h-5 w-16" />}
              </div>
              <div className="flex flex-wrap items-end justify-between gap-x-4 gap-y-2">
                <Text color="subtle" className="max-w-72">{step.description}</Text>
                <Link href={step.href} className="ms-auto">{step.action}</Link>
              </div>
            </Card>
          </li>)}
        </ul>
      </Card>
    </section>
    <PangolinUpdate />
  </>
}
