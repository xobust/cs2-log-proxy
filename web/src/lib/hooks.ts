import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { api, type LogSummary } from './api'
import { useLiveStatus, useLiveTopic } from './live'

/** Re-renders every `ms` so relative times stay fresh. */
export function useNow(ms = 1000): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), ms)
    return () => clearInterval(t)
  }, [ms])
  return now
}

/**
 * The log list, kept current by websocket events instead of polling.
 * Refetches after every reconnect to catch up on anything missed.
 */
export function useLogs() {
  const qc = useQueryClient()
  const { generation } = useLiveStatus()
  const query = useQuery({ queryKey: ['logs'], queryFn: api.logs })

  useEffect(() => {
    if (generation > 1) qc.invalidateQueries({ queryKey: ['logs'] })
  }, [generation, qc])

  useLiveTopic<LogSummary>('logs', (msg) => {
    const log = msg.data
    qc.setQueryData<LogSummary[]>(['logs'], (old) => {
      if (!old) return old
      const rest = old.filter((l) => l.id !== log.id)
      return [log, ...rest]
    })
    qc.setQueryData(['log', log.id], log)
  })
  return query
}
