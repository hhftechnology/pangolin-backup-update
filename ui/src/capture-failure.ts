// Why a backup attempt ended unconfirmed, by the reason the controller
// recorded. Keep in step with captureFailures in the controller.
export const captureFailureText: Record<string, { message: string; next: string }> = {
  busy: { message: 'Another VPS operation was running, so the backup did not start.', next: 'Wait for the update or move to finish, then back up again.' },
  enrollment_changed: { message: 'The VPS profile or its SSH enrollment changed after backups were turned on.', next: 'Review the VPS in Hosts & DNS, then turn backups on again in Settings.' },
  host_key: { message: 'The VPS showed a host key that does not match its saved fingerprint.', next: 'Check the fingerprint on the VPS console. If the server was not rebuilt, stop and find out why.' },
  connection: { message: 'The controller could not sign in to the VPS or finish its prerequisite check.', next: 'Check that the VPS is reachable, then run Check prerequisites in Hosts & DNS.' },
  prerequisites: { message: 'The VPS is missing something backups need.', next: 'Run Check prerequisites in Hosts & DNS, install what it lists, then back up again.' },
  database: { message: 'The Pangolin database snapshot could not be read or failed its integrity check.', next: 'Run Check prerequisites, and check that Pangolin’s SQLite database is readable by the backup user or helper.' },
  stack_files: { message: 'The Pangolin folder files (Compose file, .env and config) could not be copied.', next: 'Check that docker-compose.yml and config/config.yml exist in the saved Pangolin folder, then back up again.' },
  size_limit: { message: 'The backup is larger than the archive size limit.', next: 'Raise PABU_MAX_ARCHIVE_MB (up to 2048), or remove large files from the Pangolin config folder. A backup over SSH also carries at most 64 MiB of database.' },
  timeout: { message: 'The backup took longer than the capture time limit.', next: 'Check the VPS’s connection and load, then back up again.' },
  seal: { message: 'The encrypted archive could not be written to the vault.', next: 'Check free space and permissions of the vault folder, then back up again.' },
  unknown: { message: 'The backup did not finish.', next: 'Check Activity and the controller logs, then back up again.' },
}

const MiB = 1024 * 1024

// With the controller's archive size limit, a size_limit failure names it.
export function captureFailure(reason?: string, maxArchiveBytes?: number) {
  if (!reason || !Object.hasOwn(captureFailureText, reason)) return undefined
  const text = captureFailureText[reason]
  if (reason === 'size_limit' && maxArchiveBytes !== undefined && maxArchiveBytes >= MiB) {
    return { ...text, message: `The backup is larger than the ${Math.floor(maxArchiveBytes / MiB)} MiB archive size limit.` }
  }
  return text
}
