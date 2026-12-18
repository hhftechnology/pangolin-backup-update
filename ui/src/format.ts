export const dateTimeFormatter = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' })

export function formatDateTime(iso: string): string {
  const ms = Date.parse(iso)
  return Number.isFinite(ms) ? dateTimeFormatter.format(new Date(ms)) : iso
}

export function formatDateTimeInZone(iso: string, timeZone?: string): string {
  const ms = Date.parse(iso)
  if (!Number.isFinite(ms)) return iso
  if (!timeZone) return dateTimeFormatter.format(new Date(ms))
  try {
    return new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short', timeZone }).format(new Date(ms))
  } catch {
    return dateTimeFormatter.format(new Date(ms))
  }
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return '0 B'
  if (bytes < 1024) return `${bytes} B`
  const mib = bytes / (1024 * 1024)
  if (mib >= 1) return `${mib.toFixed(1)} MiB`
  return `${(bytes / 1024).toFixed(1)} KiB`
}

export function formatElapsedSince(iso: string, nowMs: number = Date.now()): string {
  const started = Date.parse(iso)
  if (!Number.isFinite(started)) return ''
  const sec = Math.max(0, Math.floor((nowMs - started) / 1000))
  if (sec < 60) return `${sec}s ago`
  const min = Math.floor(sec / 60)
  if (min < 60) return `${min}m ${sec % 60}s ago`
  const hr = Math.floor(min / 60)
  return `${hr}h ${min % 60}m ago`
}

export function formatAgeHours(hours: number): string {
  if (!Number.isFinite(hours) || hours < 0) return 'just now'
  if (hours < 1) return `${Math.max(1, Math.round(hours * 60))}m ago`
  if (hours < 48) return `${hours.toFixed(1)}h ago`
  return `${(hours / 24).toFixed(1)}d ago`
}
