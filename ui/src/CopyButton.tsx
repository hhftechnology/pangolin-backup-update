import { useEffect, useState } from 'react'
import { Check, Copy } from 'lucide-react'
import { Button } from './yads/components/Button'

export function CopyButton({ value, label = 'Copy', ariaLabel }: { value: string; label?: string; ariaLabel?: string }) {
  const [copied, setCopied] = useState(false)
  useEffect(() => {
    if (!copied) return
    const timer = window.setTimeout(() => setCopied(false), 2000)
    return () => window.clearTimeout(timer)
  }, [copied])

  async function copy() {
    try {
      await navigator.clipboard.writeText(value)
      setCopied(true)
    } catch {
      setCopied(false)
    }
  }

  return (
    <Button
      type="button"
      size="small"
      appearance="secondary"
      startIcon={copied ? Check : Copy}
      aria-label={ariaLabel ?? label}
      onClick={() => { void copy() }}
    >
      {copied ? 'Copied' : label}
    </Button>
  )
}
