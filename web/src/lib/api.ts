export interface LogSummary {
  id: number
  name: string
  server_id: number
  server_name: string
  instance_token: string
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

export type ReceiverMode = 'all' | 'servers' | 'manual'

export interface Receiver {
  id: number
  name: string
  url: string
  delay_seconds: number
  enabled: boolean
  mode: ReceiverMode
  server_ids: number[]
  created_at: string
  manual_logs: number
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
  mode: ReceiverMode
  server_ids: number[]
}

export const receiverInput = (r: Receiver): ReceiverInput => ({
  name: r.name,
  url: r.url,
  delay_seconds: r.delay_seconds,
  enabled: r.enabled,
  mode: r.mode,
  server_ids: r.server_ids,
})

export interface Server {
  id: number
  unique_token: string
  name: string
  auto_added: boolean
  created_at: string
  last_seen: string | null
  server_addr: string
  log_count: number
}

/** A receiver's relation to one game. */
export interface LogReceiver {
  receiver_id: number
  name: string
  enabled: boolean
  mode: ReceiverMode
  auto: boolean
  manual: boolean
  position: number | null
  last_error: string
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
  renameLog: (id: number, name: string) =>
    request<LogSummary>(`/api/v1/logs/${id}`, { method: 'PATCH', body: JSON.stringify({ name }) }),
  logReceivers: (id: number) => request<LogReceiver[]>(`/api/v1/logs/${id}/receivers`),
  addLogToReceiver: (receiverId: number, logId: number) =>
    request<unknown>(`/api/v1/receivers/${receiverId}/logs/${logId}`, { method: 'PUT' }),
  removeLogFromReceiver: (receiverId: number, logId: number) =>
    request<unknown>(`/api/v1/receivers/${receiverId}/logs/${logId}`, { method: 'DELETE' }),
  servers: () => request<Server[]>('/api/v1/servers'),
  createServer: (s: { unique_token: string; name: string }) =>
    request<Server>('/api/v1/servers', { method: 'POST', body: JSON.stringify(s) }),
  renameServer: (id: number, name: string) =>
    request<Server>(`/api/v1/servers/${id}`, { method: 'PUT', body: JSON.stringify({ name }) }),
  deleteServer: (id: number) => request<unknown>(`/api/v1/servers/${id}`, { method: 'DELETE' }),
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
