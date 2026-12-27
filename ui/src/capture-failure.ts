// Why a backup attempt ended unconfirmed, by the reason the controller
// recorded. Keep in step with captureFailures in the controller, except
// size_limit: the stored reason does not say which limit failed (archive
// bytes, 1000 files and folders, or 64 MiB of database over SSH), so this
// text names each limit and asserts none.
export const captureFailureText: Record<string, { message: string; next: string }> = {
  busy: { message: 'Another VPS operation was running, so the backup did not start.', next: 'Wait for the update or move to finish, then back up again.' },
  enrollment_changed: { message: 'The VPS profile or its SSH enrollment changed after backups were turned on.', next: 'Review the VPS in Hosts & DNS, then turn backups on again in Settings.' },
  host_key: { message: 'The VPS showed a host key that does not match its saved fingerprint.', next: 'Check the fingerprint on the VPS console. If the server was not rebuilt, stop and find out why.' },
  connection: { message: 'The controller could not sign in to the VPS or finish its prerequisite check.', next: 'Check that the VPS is reachable, then run Check prerequisites in Hosts & DNS.' },
  prerequisites: { message: 'The VPS is missing something backups need.', next: 'Run Check prerequisites in Hosts & DNS, install what it lists, then back up again.' },
  database: { message: 'The Pangolin database snapshot could not be read or failed its integrity check.', next: 'Run Check prerequisites, and check that Pangolin’s SQLite database is readable by the backup user or helper.' },
  stack_files: { message: 'The Pangolin folder files (Compose file, .env and config) could not be copied.', next: 'Check that docker-compose.yml and config/config.yml exist in the saved Pangolin folder, then back up again.' },
  size_limit: { message: 'The backup is over one of its size limits.', next: 'If it is over the archive size limit, raise PABU_MAX_ARCHIVE_MB (up to 2048) or remove large files from the Pangolin config folder. A backup also holds at most 1000 files and folders, and a backup over SSH carries at most 64 MiB of database, which PABU_MAX_ARCHIVE_MB does not change: for those, remove files that are not needed or make the database smaller, for example by pruning old logs in Pangolin.' },
  timeout: { message: 'The backup took longer than the capture time limit.', next: 'Check the VPS’s connection and load, then back up again.' },
  seal: { message: 'The encrypted archive could not be written to the vault.', next: 'Check free space and permissions of the vault folder, then back up again.' },
  unknown: { message: 'The backup did not finish.', next: 'Check Activity and the controller logs, then back up again.' },
}

const MiB = 1024 * 1024
// The largest PABU_MAX_ARCHIVE_MB the controller accepts
// (maxConfigurableArchiveMB in the controller).
const maxArchiveMB = 2048

// With the controller's archive size limit, a size_limit failure names it
// as one of the limits, without saying it was the one exceeded. At the
// largest limit, raising it is not offered, because no larger value is
// accepted.
export function captureFailure(reason?: string, maxArchiveBytes?: number) {
  if (!reason || !Object.hasOwn(captureFailureText, reason)) return undefined
  const text = captureFailureText[reason]
  if (text && reason === 'size_limit' && maxArchiveBytes !== undefined && maxArchiveBytes >= MiB) {
    const mib = Math.floor(maxArchiveBytes / MiB)
    const advice = mib >= maxArchiveMB
      ? `If it is over the ${mib} MiB archive size limit, the largest PABU_MAX_ARCHIVE_MB allows, remove large files from the Pangolin config folder`
      : `If it is over the ${mib} MiB archive size limit, raise PABU_MAX_ARCHIVE_MB above ${mib} (up to ${maxArchiveMB}) or remove large files from the Pangolin config folder`
    return { ...text, next: text.next.replace(`If it is over the archive size limit, raise PABU_MAX_ARCHIVE_MB (up to ${maxArchiveMB}) or remove large files from the Pangolin config folder`, advice) }
  }
  return text
}
