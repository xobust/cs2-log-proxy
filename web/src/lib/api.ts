export interface LogSummary {
  id: number
  server_token: string
  game_map: string
  server_addr: string
  steam_id: string
  started_at: string
  start_offset: number
  last_offset: number
  gap_bytes: number
  chunk_count: number
  game_state: string
  team_ct: string
  team_t: string
  score_ct: number
  score_t: number
  created_at: string
  last_activity: string
}

export interface Receiver {
  id: number
  name: string
  url: string
  delay_seconds: number
  enabled: boolean
  created_at: string
  pending_logs: number
  lag_bytes: number
  last_error: string
  last_forward: string | null
}

export interface ReceiverInput {
  name: string
  url: string
  delay_seconds: number
  enabled: boolean
}

export interface Stats {
  total_logs: number
  active_logs: number
  active_servers: number
  chunks_per_minute: number
  bytes_per_minute: number
  total_bytes: number
  forwarder_leader: string
  leader_since: string | null
  leader_heartbeat: string | null
  instance: string
  instance_is_leader: boolean
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    ...init,
    headers: init?.body ? { 'Content-Type': 'application/json' } : undefined,
  })
  if (!res.ok) {
    const text = (await res.text()).trim()
    throw new Error(text || `${res.status} ${res.statusText}`)
  }
  return res.json() as Promise<T>
}

export const api = {
  logs: () => request<LogSummary[]>('/api/v1/logs?limit=500'),
  log: (id: number) => request<LogSummary>(`/api/v1/logs/${id}`),
  stats: () => request<Stats>('/api/v1/stats'),
  receivers: () => request<Receiver[]>('/api/v1/receivers'),
  createReceiver: (r: ReceiverInput) =>
    request<Receiver>('/api/v1/receivers', { method: 'POST', body: JSON.stringify(r) }),
  updateReceiver: (id: number, r: ReceiverInput) =>
    request<Receiver>(`/api/v1/receivers/${id}`, { method: 'PUT', body: JSON.stringify(r) }),
  deleteReceiver: (id: number) => request<unknown>(`/api/v1/receivers/${id}`, { method: 'DELETE' }),

  /** Raw log text from `from`, plus the offset it ends at. */
  async rawLog(id: number, from = 0): Promise<{ text: string; end: number }> {
    const res = await fetch(`/api/v1/logs/${id}/raw?from=${from}`)
    if (!res.ok) throw new Error(`${res.status} ${res.statusText}`)
    const text = await res.text()
    const start = Math.max(from, Number(res.headers.get('X-Log-Start-Offset') ?? 0))
    return { text, end: start + new TextEncoder().encode(text).length }
  },
}

export const rawLogUrl = (id: number) => `/api/v1/logs/${id}/raw?download=1`
