import { useEffect, useRef, useState, type FormEvent } from 'react'
import { LogIn } from 'lucide-react'
import { signIn } from './api'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Field } from './yads/components/Field/Field'
import { Input } from './yads/components/Input/Input'

/**
 * The operator sign-in form. The password lives only in this component's
 * state until it is sent, and is cleared whatever the answer.
 */
export function LoginCard({ focusOnOpen = false }: { focusOnOpen?: boolean }) {
  const [password, setPassword] = useState('')
  const [pending, setPending] = useState(false)
  const [error, setError] = useState<{ message: string; field: boolean }>()
  const field = useRef<HTMLInputElement>(null)
  const mounted = useRef(true)

  useEffect(() => {
    mounted.current = true
    if (focusOnOpen) field.current?.focus()
    return () => { mounted.current = false }
  }, [focusOnOpen])

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (pending) return
    if (!password) {
      setError({ message: 'Enter the operator password.', field: true })
      field.current?.focus()
      return
    }
    setPending(true)
    setError(undefined)
    const result = await signIn(password)
    if (!mounted.current) return
    setPassword('')
    setPending(false)
    if (!result.ok) {
      setError({ message: result.message, field: result.kind === 'password' })
      field.current?.focus()
    }
  }

  return (
    <form className="flex flex-col gap-4" onSubmit={event => { void submit(event) }} aria-label="Operator sign-in" noValidate>
      <Field
        label="Operator password"
        description="Run docker compose exec controller /pangolin-backup operator-token on the server to see it."
        error={error?.field ? error.message : undefined}
      >
        <Input
          ref={field}
          type="password"
          name="password"
          autoComplete="current-password"
          spellCheck={false}
          value={password}
          readOnly={pending}
          onChange={event => setPassword(event.target.value)}
          required
        />
      </Field>
      {error && !error.field && (
        <div role="alert">
          <Banner type="danger" title="Couldn’t sign in">{error.message}</Banner>
        </div>
      )}
      <div>
        <Button type="submit" startIcon={LogIn} disabled={pending}>{pending ? 'Signing in…' : 'Sign in'}</Button>
      </div>
      <span className="sr-only" role="status">{pending ? 'Signing in' : error?.field ? error.message : ''}</span>
    </form>
  )
}
