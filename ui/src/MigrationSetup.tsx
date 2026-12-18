import { Badge } from './yads/components/Badge'
import { Card } from './yads/components/Card'
import { Link } from './yads/components/Link'
import { Heading, Text } from './yads/components/Text'
import type { Host } from './hosts-dns-api'

export function MigrationSetup({ source, destination, credentialRefs, mapped }: {
  source?: Host; destination?: Host; credentialRefs: string[]; mapped: number
}) {
  function hostStep(host: Host | undefined, role: 'source' | 'destination') {
    const enrolled = !!host?.credentialRef && credentialRefs.includes(host.credentialRef)
    return <li className="flex min-w-0 flex-col gap-2">
      <Heading level={4} size="base">{role === 'source' ? '1. Enroll the source VPS' : '2. Enroll the destination VPS'}</Heading>
      <Text color="subtle">{role === 'source'
        ? 'Add the VPS that currently serves Pangolin. Verify its SSH host fingerprint independently.'
        : 'Add a separate VPS with its own SSH identity. Check its free space and local port usage before staging.'}</Text>
      <div className="flex flex-wrap items-center gap-2">
        <Link href="#hosts/vps">{role === 'source' ? 'Manage source profile' : 'Manage destination profile'}</Link>
        <Badge>{!host ? 'Not selected' : enrolled ? 'Credential reference configured' : 'SSH enrollment missing'}</Badge>
      </div>
      {host && !enrolled && <Text color="subtle">Configure and assign a mounted SSH credential reference before checking this VPS.</Text>}
    </li>
  }

  return <Card padding={4} className="gap-3 sm:p-6">
    <Heading level={3} size="lg">Set up a migration rehearsal</Heading>
    <Text color="subtle">Choose the two profiles below, map the existing records, then save the draft to check both VPS hosts together. Those read-only checks do not certify capacity, prove public reachability, or authorize deployment.</Text>
    <ol className="flex flex-col gap-4">
      {hostStep(source, 'source')}
      {hostStep(destination, 'destination')}
      <li className="flex flex-col gap-2">
        <Heading level={4} size="base">3. Map the source’s existing A records</Heading>
        <Text color="subtle">Keep the hostname, Pangolin URL and AAAA records unchanged. The draft can propose only a replacement IPv4 address. Porkbun and other providers are manual, check-only.</Text>
        <div className="flex flex-wrap items-center gap-2">
          <Link href="#hosts/domains">Manage domain mappings</Link>
          <Badge>{mapped ? mapped + ' A records mapped' : 'No source A records mapped'}</Badge>
        </div>
      </li>
    </ol>
  </Card>
}
