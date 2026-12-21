import { useRef } from 'react'
import { AlertDialog } from './yads/components/AlertDialog'
import { Button } from './yads/components/Button'

export function ConfirmDialog({
  open,
  title,
  description,
  confirmLabel,
  cancelLabel = 'Cancel',
  destructive = false,
  busy = false,
  disabled = false,
  children,
  onConfirm,
  onOpenChange,
}: {
  open: boolean
  title: string
  description: string
  confirmLabel: string
  cancelLabel?: string
  destructive?: boolean
  busy?: boolean
  disabled?: boolean
  children?: React.ReactNode
  onConfirm: () => void
  onOpenChange: (open: boolean) => void
}) {
  const cancel = useRef<HTMLButtonElement>(null)
  return (
    <AlertDialog open={open} onOpenChange={next => { if (!busy) onOpenChange(next) }}>
      <AlertDialog.Popup width={480} initialFocus={cancel}>
        <AlertDialog.Title>{title}</AlertDialog.Title>
        <AlertDialog.Body className="flex flex-col gap-3 wrap-anywhere">
          <AlertDialog.Description>{description}</AlertDialog.Description>
          {children}
        </AlertDialog.Body>
        <div className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
          <AlertDialog.Close disabled={busy} render={
            <Button ref={cancel} type="button" appearance="secondary">{cancelLabel}</Button>
          } />
          <Button
            type="button"
            appearance={destructive ? 'destructive' : 'primary'}
            disabled={busy || disabled}
            onClick={onConfirm}
          >
            {busy ? 'Working…' : confirmLabel}
          </Button>
        </div>
      </AlertDialog.Popup>
    </AlertDialog>
  )
}
