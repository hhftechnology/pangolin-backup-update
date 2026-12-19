import { useCallback, useEffect, useRef, useState } from 'react'

export function useResource<T>(
  loader: (signal: AbortSignal) => Promise<T>,
  options: { pollMs?: number; enabled?: boolean } = {},
) {
  const { pollMs = 0, enabled = true } = options
  const [data, setData] = useState<T>()
  const [error, setError] = useState<Error>()
  const [loading, setLoading] = useState(true)
  const [generation, setGeneration] = useState(0)
  const loaderRef = useRef(loader)
  useEffect(() => {
    loaderRef.current = loader
  }, [loader])

  const refresh = useCallback(() => {
    setError(undefined)
    setLoading(true)
    setGeneration(n => n + 1)
  }, [])

  useEffect(() => {
    if (!enabled) return
    const controller = new AbortController()
    loaderRef.current(controller.signal).then(
      value => {
        if (!controller.signal.aborted) {
          setData(value)
          setError(undefined)
          setLoading(false)
        }
      },
      err => {
        if (!controller.signal.aborted) {
          setError(err instanceof Error ? err : new Error('Request failed'))
          setLoading(false)
        }
      },
    )
    return () => controller.abort()
  }, [enabled, generation])

  useEffect(() => {
    if (!enabled || pollMs <= 0) return
    const timer = window.setInterval(() => {
      if (document.visibilityState === 'visible') refresh()
    }, pollMs)
    return () => window.clearInterval(timer)
  }, [enabled, pollMs, refresh])

  return { data, setData, error, loading, refresh }
}
