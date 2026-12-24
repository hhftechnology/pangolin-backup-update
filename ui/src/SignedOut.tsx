import { useEffect, useRef, type ReactNode } from 'react'
import { LogIn } from 'lucide-react'
import type { RemoteLogout, SignedOutReason } from './auth'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'
import { Heading, Text } from './yads/components/Text'

const titles: Record<SignedOutReason, string> = {
  'initial': 'Sign in to Pangolin Backup & Move',
  'signed-out': 'You’re signed out',
  'expired': 'Your session ended',
  'other-tab': 'You signed out in another tab',
}

const explanations: Record<SignedOutReason, string> = {
  'initial': 'Sign in with the operator password to see backups, hosts and settings.',
  'signed-out': 'Nothing from your session is shown on this page any more.',
  'expired': 'The controller no longer accepts this session, so private screens were closed. Sign in again to continue.',
  'other-tab': 'Private screens were closed in this tab too. Sign in again to continue.',
}

/** What the page shows while nobody is signed in. It holds no controller data. */
export function SignedOutShell({ children }: { children: ReactNode }) {
  return (
    <main className="flex min-h-dvh items-center justify-center bg-surface-background-primary p-4">
      <div className="flex w-full max-w-110 flex-col gap-4">
        <img src="/logo.svg" alt="HHF Technology" className="h-auto w-12" />
        {children}
      </div>
    </main>
  )
}

export function SignedOut({ reason = 'signed-out', remoteLogout, onSignIn, children }: {
  reason?: SignedOutReason
  remoteLogout?: RemoteLogout
  onSignIn?: () => void
  children?: ReactNode
}) {
  const heading = useRef<HTMLHeadingElement>(null)
  useEffect(() => {
    document.title = 'Signed out | Pangolin Backup & Move'
    heading.current?.focus()
  }, [reason])

  return (
    <SignedOutShell>
      <Card padding={4} className="gap-4 sm:p-6">
        <div className="flex flex-col gap-1">
          <Heading ref={heading} tabIndex={-1} level={1} size="lg" className="outline-none">{titles[reason]}</Heading>
          <Text color="subtle">{explanations[reason]}</Text>
        </div>
        <span className="sr-only" role="status">{titles[reason]}</span>
        {reason === 'signed-out' && remoteLogout === 'unconfirmed' && (
          <Banner type="warning" title="Sign-out not confirmed by the controller">
            This page is cleared, but the controller did not confirm that the old sign-in stopped working. Close the browser to make sure a saved password is forgotten.
          </Banner>
        )}
        {children ?? (onSignIn && (
          <div><Button type="button" startIcon={LogIn} onClick={onSignIn}>Sign in again</Button></div>
        ))}
      </Card>
    </SignedOutShell>
  )
}
