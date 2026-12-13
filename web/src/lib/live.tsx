import { createContext, useContext, useEffect, useState, useSyncExternalStore, type ReactNode } from 'react'

export type LiveStatus = 'connecting' | 'connected' | 'disconnected'

export interface LiveMessage<T = unknown> {
  topic: string
  event: string
  data: T
}

type Listener = (msg: LiveMessage) => void

/**
 * One websocket shared by the whole app. Reconnects with backoff (Cloud Run
 * and instance failover both drop connections) and resubscribes to every
 * topic that still has listeners.
 */
class LiveClient {
  private ws: WebSocket | null = null
  private listeners = new Map<string, Set<Listener>>()
  private statusListeners = new Set<() => void>()
  private attempts = 0
  private timer: ReturnType<typeof setTimeout> | undefined
  private stopped = false
  status: LiveStatus = 'connecting'
  /** Increments on every successful (re)connect so views can resync. */
  generation = 0

  start() {
    this.stopped = false
    this.connect()
  }

  stop() {
    this.stopped = true
    clearTimeout(this.timer)
    this.ws?.close()
  }

  private setStatus(s: LiveStatus) {
    this.status = s
    this.statusListeners.forEach((l) => l())
  }

  private connect() {
    const proto = location.protocol === 'https:' ? 'wss' : 'ws'
    const ws = new WebSocket(`${proto}://${location.host}/ws`)
    this.ws = ws
    this.setStatus('connecting')
    ws.onopen = () => {
      this.attempts = 0
      this.generation++
      for (const topic of this.listeners.keys()) this.send({ type: 'subscribe', topic })
      this.setStatus('connected')
    }
    ws.onmessage = (e) => {
      try {
        const msg = JSON.parse(e.data) as LiveMessage
        this.listeners.get(msg.topic)?.forEach((l) => l(msg))
      } catch {
        /* ignore malformed messages */
      }
    }
    ws.onclose = () => {
      if (this.ws !== ws) return
      this.ws = null
      this.setStatus('disconnected')
      if (this.stopped) return
      const delay = Math.min(10_000, 500 * 2 ** this.attempts++) * (0.75 + Math.random() / 2)
      this.timer = setTimeout(() => this.connect(), delay)
    }
  }

  private send(msg: object) {
    if (this.ws?.readyState === WebSocket.OPEN) this.ws.send(JSON.stringify(msg))
  }

  subscribe(topic: string, listener: Listener): () => void {
    let set = this.listeners.get(topic)
    if (!set) {
      set = new Set()
      this.listeners.set(topic, set)
      this.send({ type: 'subscribe', topic })
    }
    set.add(listener)
    return () => {
      set.delete(listener)
      if (set.size === 0) {
        this.listeners.delete(topic)
        this.send({ type: 'unsubscribe', topic })
      }
    }
  }

  onStatus = (l: () => void) => {
    this.statusListeners.add(l)
    return () => this.statusListeners.delete(l)
  }
}

const LiveContext = createContext<LiveClient | null>(null)

export function LiveProvider({ children }: { children: ReactNode }) {
  const [client] = useState(() => new LiveClient())
  useEffect(() => {
    client.start()
    return () => client.stop()
  }, [client])
  return <LiveContext.Provider value={client}>{children}</LiveContext.Provider>
}

function useClient() {
  const c = useContext(LiveContext)
  if (!c) throw new Error('LiveProvider missing')
  return c
}

export function useLiveStatus(): { status: LiveStatus; generation: number } {
  const c = useClient()
  const status = useSyncExternalStore(c.onStatus, () => c.status)
  const generation = useSyncExternalStore(c.onStatus, () => c.generation)
  return { status, generation }
}

/** Calls `onMessage` for every message on `topic` while mounted. */
export function useLiveTopic<T>(topic: string | null, onMessage: (msg: LiveMessage<T>) => void) {
  const c = useClient()
  const [handler] = useState(() => ({ current: onMessage }))
  handler.current = onMessage
  useEffect(() => {
    if (!topic) return
    return c.subscribe(topic, (m) => handler.current(m as LiveMessage<T>))
  }, [c, topic, handler])
}
