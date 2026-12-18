import { AlertDialog } from '@base-ui/react/alert-dialog'
import { Button } from './yads/components/Button'
import { Heading, Text } from './yads/components/Text'
import { backdrop, popup, viewport } from './yads/components/Dialog/styles'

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
  return (
    <AlertDialog.Root open={open} onOpenChange={next => { if (!busy) onOpenChange(next) }}>
      <AlertDialog.Portal>
        <AlertDialog.Backdrop className={backdrop()} />
        <AlertDialog.Viewport className={viewport()}>
          <AlertDialog.Popup className={popup({ className: 'max-w-lg' })}>
            <AlertDialog.Title render={<Heading level={2} size="lg" />}>{title}</AlertDialog.Title>
            <AlertDialog.Description render={<Text color="subtle" />}>{description}</AlertDialog.Description>
            {children}
            <div className="flex flex-wrap justify-end gap-2 pt-2">
              <AlertDialog.Close render={<Button type="button" appearance="secondary" disabled={busy}>{cancelLabel}</Button>} />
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
        </AlertDialog.Viewport>
      </AlertDialog.Portal>
    </AlertDialog.Root>
  )
}
