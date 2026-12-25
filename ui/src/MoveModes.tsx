import type { RehearsalDraft } from './hosts-dns-api'
import { Field } from './yads/components/Field/Field'
import { Link } from './yads/components/Link'
import { SegmentedControl } from './yads/components/SegmentedControl'
import { Heading, Text } from './yads/components/Text'

export type MoveMode = 'automatic' | 'assisted' | 'manual'

export function isMoveMode(value: unknown): value is MoveMode {
  return value === 'automatic' || value === 'assisted' || value === 'manual'
}

// What each mode does and what it means for the person moving, shown before
// they pick one.
export const moveModeText: Readonly<Record<MoveMode, { title: string; short: string; does: string; means: string }>> = {
  automatic: {
    title: 'Automatic',
    short: 'Automatic',
    does: 'The controller moves the stack, checks the destination and changes your Cloudflare A records itself.',
    means: 'Needs Cloudflare DNS-only records and a DNS edit token when you start. Shortest downtime. Works with public SSH, or private SSH whose enrollment names the public IPv4.',
  },
  assisted: {
    title: 'Assisted',
    short: 'Assisted',
    does: 'The controller moves the stack and checks the destination, then shows the exact records to change and waits until public DNS shows the new address.',
    means: 'Works with any DNS provider and no DNS token. Your sites are down from the source stop until your DNS change is visible, so lower the TTL first. The source stays stopped even if you never change DNS.',
  },
  manual: {
    title: 'Manual (native move off)',
    short: 'Manual',
    does: 'The controller runs no move. It shows the steps to copy, restore and switch DNS yourself with your backups.',
    means: 'Nothing on either server is touched by a move job. You control every step and the downtime.',
  },
}

export function MoveModePicker({ modes, value, disabled, onChange }: {
  modes: MoveMode[]; value: MoveMode; disabled?: boolean; onChange: (mode: MoveMode) => void
}) {
  const label = 'How should the move run?'
  return <div className="flex min-w-0 flex-col gap-2">
    <Field label={label} nativeLabel={false}>
      <SegmentedControl aria-label={label} value={value} disabled={disabled} className="max-w-full self-start"
        onValueChange={next => { if (isMoveMode(next) && modes.includes(next)) onChange(next) }}>
        {modes.map(mode => <SegmentedControl.Item key={mode} aria-label={moveModeText[mode].title} value={mode}
          className="max-sm:px-1.5 max-sm:text-sm">{moveModeText[mode].short}</SegmentedControl.Item>)}
      </SegmentedControl>
    </Field>
    <dl className="flex min-w-0 flex-col gap-2">
      {modes.map(mode => <div key={mode} data-mode={mode} data-selected={mode === value} className="min-w-0">
        <dt><Text render={<span />} weight="semibold">{moveModeText[mode].title}{mode === value ? ' · selected' : ''}</Text></dt>
        <dd className="flex min-w-0 flex-col gap-1">
          <Text render={<span />}>{moveModeText[mode].does}</Text>
          <Text render={<span />} color="subtle">{moveModeText[mode].means}</Text>
        </dd>
      </div>)}
    </dl>
    {modes.length < 3 && <Text size="sm" color="subtle">This controller's owner limited the move modes with PABU_MOVE_MODES.</Text>}
  </div>
}

// ManualMoveSteps is the checklist for a move the person runs themselves.
export function ManualMoveSteps({ draft }: { draft: RehearsalDraft }) {
  const target = draft.selection.destinationIpv4 ?? 'the destination public IPv4'
  return <div className="flex min-w-0 flex-col gap-3 wrap-anywhere">
    <Heading level={4} size="base">Move it yourself</Heading>
    <Text>This move is set to Manual, so the controller won't stop, copy or start anything. Follow these steps on your own schedule.</Text>
    <ol className="list-decimal space-y-1 ps-5">
      <li>A day ahead, lower the TTL of each record below so the switch spreads quickly.</li>
      <li>Stop Pangolin on {draft.source.name} with <code>docker compose stop</code> in its Pangolin folder, so nothing changes while you copy.</li>
      <li>On <Link href="#backups">Backups</Link>, take a full-stack backup of {draft.source.name} and download it with your recovery key at hand.</li>
      <li>On {draft.destination.name}, restore it into the same Pangolin folder, make root its owner and run <code>archive check-stack</code>, as the README's "Rebuild the whole stack from a backup" section shows.</li>
      <li>Start Pangolin on {draft.destination.name}, then check the dashboard, your routes, Newt sites and CrowdSec.</li>
      <li>Change each record to {target}:</li>
    </ol>
    <ul className="list-disc ps-10">
      {draft.records.map(r => <li key={r.id}>{r.name} · {r.sourceIp} → {r.destinationIp ?? target}</li>)}
    </ul>
    <Text color="subtle">Keep {draft.source.name} stopped until public DNS shows {target} for every name. Starting it again while the destination runs gives you two copies taking writes.</Text>
  </div>
}
