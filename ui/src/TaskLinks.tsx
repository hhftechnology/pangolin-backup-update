import { Button } from './yads/components/Button'
import { Link } from './yads/components/Link'

type Task = { label: string; href: string } | { label: string; target: string; disabled?: boolean }

export function TaskLinks({ label, tasks }: { label: string; tasks: Task[] }) {
  return <nav aria-label={label} className="flex flex-wrap items-center gap-x-4 gap-y-2">
    {tasks.map(task => 'href' in task
      ? <Link key={task.label} href={task.href}>{task.label}</Link>
      : <Button key={task.label} disabled={task.disabled} appearance="secondary" onClick={() => {
        const heading = document.getElementById(task.target)
        if (!heading) return
        heading.focus({ preventScroll: true })
        heading.scrollIntoView({ block: 'start' })
      }}>{task.label}</Button>)}
  </nav>
}
