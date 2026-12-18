import { Component, lazy, type ComponentType, type ErrorInfo, type ReactNode } from 'react'
import { Banner } from './yads/components/Banner'
import { Button } from './yads/components/Button'
import { Card } from './yads/components/Card'

type State = { hasError: boolean; message: string }

export class ErrorBoundary extends Component<{
  routeKey?: string
  children: ReactNode
}, State> {
  state: State = { hasError: false, message: '' }

  static getDerivedStateFromError(error: Error): State {
    return {
      hasError: true,
      message: error?.message || 'This view hit an unexpected rendering or chunk loading problem.',
    }
  }

  componentDidCatch(error: Error, _info: ErrorInfo) {
    // Keep operator data and secrets out of global telemetry.
    void error
  }

  componentDidUpdate(prevProps: { routeKey?: string }) {
    if (prevProps.routeKey !== this.props.routeKey && this.state.hasError) {
      this.setState({ hasError: false, message: '' })
    }
  }

  render() {
    if (this.state.hasError) {
      return (
        <Card padding={4} className="max-w-160 gap-3" role="alert">
          <Banner type="danger" title="View could not be displayed">
            {this.state.message}
          </Banner>
          <div className="flex flex-wrap gap-2">
            <Button type="button" onClick={() => this.setState({ hasError: false, message: '' })}>Retry</Button>
            <Button type="button" appearance="secondary" onClick={() => location.reload()}>Reload page</Button>
          </div>
        </Card>
      )
    }
    return this.props.children
  }
}

// eslint-disable-next-line @typescript-eslint/no-explicit-any
export function lazyWithRetry<T extends ComponentType<any>>(
  loader: () => Promise<{ default: T }>,
) {
  return lazy(async () => {
    try {
      return await loader()
    } catch {
      await new Promise(resolve => setTimeout(resolve, 400))
      return loader()
    }
  })
}
