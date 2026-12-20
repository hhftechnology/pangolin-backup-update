import { isRecord, requestJson } from './api'
import { useResource } from './useResource'
import { Badge } from './yads/components/Badge'
import { Link } from './yads/components/Link'
import { Text } from './yads/components/Text'

const statuses = ['current', 'update_available', 'installed_ahead', 'development', 'no_release', 'unavailable', 'off'] as const
export type ControllerReleaseStatus = typeof statuses[number]
export type ControllerRelease = { status: ControllerReleaseStatus; installed: string; latest?: string; tag?: string; releaseURL?: string }

const releasePrefix = 'https://github.com/hhftechnology/pangolin-backup-update/releases/tag/'
export const updateCommand = 'docker compose pull && docker compose up -d'

// The release page link is rebuilt from the tag, so an odd reply can't send
// the operator anywhere else.
export function parseControllerRelease(raw: unknown): ControllerRelease {
  if (!isRecord(raw) || typeof raw.installed !== 'string' || typeof raw.status !== 'string' ||
    !(statuses as readonly string[]).includes(raw.status)) {
    throw new Error('Could not read the controller release check.')
  }
  const release: ControllerRelease = { status: raw.status as ControllerReleaseStatus, installed: raw.installed }
  if (typeof raw.tag === 'string' && /^v?\d{1,9}\.\d{1,9}\.\d{1,9}$/.test(raw.tag)) {
    release.tag = raw.tag
    release.latest = raw.tag.replace(/^v/, '')
    release.releaseURL = releasePrefix + raw.tag
  } else if (release.status === 'update_available') {
    throw new Error('Could not read the controller release check.')
  }
  return release
}

async function readControllerRelease(signal: AbortSignal) {
  return parseControllerRelease(await requestJson('/api/v1/controller-release', {
    signal, timeoutMs: 15000, fallbackError: 'Could not check for a newer controller release.',
  }))
}

// The controller keeps its answer for hours, so an hourly look stays cheap.
export function useControllerRelease() {
  return useResource(readControllerRelease, { pollMs: 60 * 60 * 1000 })
}

export function ControllerReleaseNote({ release }: { release?: ControllerRelease }) {
  if (!release) return null
  const notes = release.releaseURL && <Link href={release.releaseURL} external>Release notes</Link>
  switch (release.status) {
    case 'update_available':
      return <div className="flex flex-col items-start gap-1">
        <Badge color="amber">Update available: {release.latest}</Badge>
        <Text size="sm">To update, run <code className="font-mono">{updateCommand}</code> in the dashboard’s folder. If you pinned a version in <code className="font-mono">.env</code>, change <code className="font-mono">PABU_IMAGE</code> to {release.tag} first.</Text>
        {notes}
      </div>
    case 'current':
      return <Badge color="green">Up to date</Badge>
    case 'development':
      return <div className="flex flex-col items-start gap-1">
        <Badge>Development build</Badge>
        {release.latest && <Text size="sm" color="subtle">The newest stable release is {release.latest}.</Text>}
        {notes}
      </div>
    case 'installed_ahead':
      return <Text size="sm" color="subtle">Newer than the latest release ({release.latest}).</Text>
    case 'no_release':
      return <Text size="sm" color="subtle">No stable release is published yet.</Text>
    case 'unavailable':
      return <Text size="sm" color="subtle">Couldn’t check for a newer release just now. The dashboard tries again later.</Text>
    default:
      return null
  }
}
