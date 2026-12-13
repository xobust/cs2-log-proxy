export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`
  const units = ['KB', 'MB', 'GB', 'TB']
  let v = n / 1024
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v.toFixed(v < 10 ? 1 : 0)} ${units[i]}`
}

export function timeAgo(iso: string | null | undefined, now = Date.now()): string {
  if (!iso) return 'never'
  const s = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000))
  if (s < 5) return 'just now'
  if (s < 60) return `${s}s ago`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m}m ago`
  const h = Math.floor(m / 60)
  if (h < 24) return `${h}h ago`
  return `${Math.floor(h / 24)}d ago`
}

/** A log is live if it received data in the last minute. */
export function isLive(lastActivity: string, now = Date.now()): boolean {
  return now - new Date(lastActivity).getTime() < 60_000
}

export function prettyMap(map: string): string {
  if (!map) return 'unknown'
  const name = map.replace(/^(de|cs|ar|dz)_/, '')
  return name.charAt(0).toUpperCase() + name.slice(1)
}

/** A game's display title: its name, or the map. */
export function gameTitle(l: { name: string; game_map: string }): string {
  return l.name || prettyMap(l.game_map)
}

/** A server's display name: its name, or its address, or its token. */
export function serverLabel(s: { name?: string; server_name?: string; server_addr: string; unique_token?: string }): string {
  return s.name || s.server_name || s.server_addr || s.unique_token || 'unnamed server'
}
