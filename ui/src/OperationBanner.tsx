import { useState } from 'react'
import { failedMigrationOutcomes, failedUpgradeStates, readHealth, type OperationsSummary } from './api'
import { useResource } from './useResource'
import { Banner } from './yads/components/Banner'
import { Link } from './yads/components/Link'

const dismissKey = 'pabu-dismissed-operation'

function readDismissed(): string {
  try {
    return sessionStorage.getItem(dismissKey) ?? ''
  } catch {
    return ''
  }
}

/** What the banner says, or nothing when no upgrade or move needs attention. */
export function operationNotice(ops: OperationsSummary | undefined) {
  if (!ops) return undefined
  if (ops.upgrade.state === 'running') {
    return { key: 'running-upgrade', type: 'info' as const, title: 'Pangolin update in progress',
      text: 'Keep the controller running until it finishes. Restarting it now leaves the VPS in an unknown state.', href: '#updates', label: 'Open Updates' }
  }
  if (ops.migration.running) {
    return { key: 'running-move', type: 'info' as const, title: 'VPS move in progress: ' + ops.migration.stage,
      text: 'Keep the controller running until it finishes. Restarting it now can leave both servers stopped.', href: '#rehearsal', label: 'Open VPS migration' }
  }
  if ((failedUpgradeStates as readonly string[]).includes(ops.upgrade.state)) {
    return { key: 'upgrade-' + ops.upgrade.state + (ops.upgrade.at ?? ''), type: 'danger' as const, title: 'The last Pangolin update needs your attention',
      text: 'Check the VPS before you retry or reopen traffic. The Updates page explains what happened.', href: '#updates', label: 'Open Updates' }
  }
  if ((failedMigrationOutcomes as readonly string[]).includes(ops.migration.outcome)) {
    return { key: 'move-' + ops.migration.revision + ops.migration.outcome, type: 'danger' as const, title: 'The last VPS move needs your attention',
      text: ops.migration.changed > 0 ? ops.migration.changed + ' DNS record(s) were already switched. Check both servers and DNS now.'
        : 'Check both servers and DNS before you take any other action.', href: '#rehearsal', label: 'Open VPS migration' }
  }
  return undefined
}

/** Shown on every page while an upgrade or move runs or after one fails. */
export function OperationBanner() {
  const health = useResource(readHealth, { pollMs: 10_000 })
  const [dismissed, setDismissed] = useState(readDismissed)
  const notice = operationNotice(health.data?.operations)
  if (!notice || dismissed === notice.key) return null
  const dismiss = notice.type === 'danger' ? () => {
    try { sessionStorage.setItem(dismissKey, notice.key) } catch { /* the banner still hides for this view */ }
    setDismissed(notice.key)
  } : undefined
  return <div className="min-w-0" role={notice.type === 'danger' ? 'alert' : 'status'}>
    <Banner type={notice.type} title={notice.title} onDismiss={dismiss} dismissLabel="Hide until next visit"
      action={<Link href={notice.href}>{notice.label}</Link>}>
      {notice.text}
    </Banner>
  </div>
}
