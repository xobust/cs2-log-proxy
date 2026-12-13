import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useVirtualizer } from '@tanstack/react-virtual'
import { ArrowDownToLine, ChevronLeft, Download, Pause, Pencil, Search } from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useParams } from 'react-router'
import { toast } from 'sonner'
import { GameReceivers } from '@/components/game-receivers'
import { RenameDialog } from '@/components/rename-dialog'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader } from '@/components/ui/card'
import { InputGroup, InputGroupAddon, InputGroupInput } from '@/components/ui/input-group'
import { Skeleton } from '@/components/ui/skeleton'
import { api, rawLogUrl, type LogSummary } from '@/lib/api'
import { formatBytes, gameTitle, isLive, prettyMap, serverLabel, timeAgo } from '@/lib/format'
import { useNow } from '@/lib/hooks'
import { useLiveStatus, useLiveTopic } from '@/lib/live'
import { cn } from '@/lib/utils'

interface ChunkEvent {
  begin: number
  end: number
  text: string
}

const encoder = new TextEncoder()

/**
 * Loads a log and keeps it live. Subscribes before fetching so no chunk is
 * missed: chunks that arrive during the fetch are buffered and applied if
 * they start at or after the fetched end. Any gap triggers a catch-up fetch.
 */
function useLiveLog(id: number) {
  const [text, setText] = useState('')
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const end = useRef(0)
  const ready = useRef(false)
  const pending = useRef<ChunkEvent[]>([])
  const fetching = useRef(false)
  const { generation } = useLiveStatus()

  const catchUp = useCallback(async () => {
    if (fetching.current) return
    fetching.current = true
    try {
      const res = await api.rawLog(id, end.current)
      if (res.end > end.current) {
        setText((t) => t + res.text)
        end.current = res.end
      }
      ready.current = true
      const buffered = pending.current
      pending.current = []
      for (const c of buffered) apply(c)
      setError(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      fetching.current = false
      setLoading(false)
    }
  }, [id])

  const apply = useCallback(
    (c: ChunkEvent) => {
      if (!ready.current) {
        pending.current.push(c)
        return
      }
      if (c.end <= end.current) return // already have it
      if (c.begin > end.current) {
        void catchUp() // missed something
        return
      }
      const skip = end.current - c.begin
      const bytes = encoder.encode(c.text)
      setText((t) => t + new TextDecoder().decode(bytes.slice(skip)))
      end.current = c.end
    },
    [catchUp],
  )

  const qc = useQueryClient()
  useLiveTopic<ChunkEvent | LogSummary>(`log:${id}`, (msg) => {
    if (msg.event === 'chunk') apply(msg.data as ChunkEvent)
    if (msg.event === 'log_updated') qc.setQueryData(['log', id], msg.data as LogSummary)
  })

  useEffect(() => {
    setText('')
    setLoading(true)
    end.current = 0
    ready.current = false
    pending.current = []
    void catchUp()
  }, [id, catchUp])

  // After a websocket reconnect, fetch anything sent while disconnected.
  useEffect(() => {
    if (generation > 1 && ready.current) void catchUp()
  }, [generation, catchUp])

  return { text, loading, error }
}

function lineClass(line: string): string {
  if (line.includes(' killed ')) return 'text-red-600 dark:text-red-400'
  if (line.includes('World triggered') || line.includes('" triggered "') || line.includes('Game Over'))
    return 'text-amber-600 dark:text-amber-400 font-medium'
  if (line.includes(' say ')) return 'text-sky-600 dark:text-sky-400'
  if (line.includes(' purchased ') || line.includes(' attacked ')) return 'text-muted-foreground'
  return ''
}

function Highlight({ text, query }: { text: string; query: string }) {
  if (!query) return <>{text}</>
  const parts = text.split(new RegExp(`(${query.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')})`, 'ig'))
  return (
    <>
      {parts.map((p, i) =>
        i % 2 === 1 ? (
          <mark key={i} className="rounded-sm bg-yellow-300/70 text-foreground dark:bg-yellow-500/40">
            {p}
          </mark>
        ) : (
          p
        ),
      )}
    </>
  )
}

const ROW_HEIGHT = 20

export function LogDetailPage() {
  const id = Number(useParams().id)
  const now = useNow()
  const meta = useQuery({ queryKey: ['log', id], queryFn: () => api.log(id), refetchInterval: 5000 })
  const { text, loading, error } = useLiveLog(id)
  const [query, setQuery] = useState('')
  const [follow, setFollow] = useState(true)
  const scrollRef = useRef<HTMLDivElement>(null)
  const qc = useQueryClient()
  const [renaming, setRenaming] = useState(false)
  const rename = useMutation({
    mutationFn: (name: string) => api.renameLog(id, name),
    onSuccess: (l) => {
      qc.setQueryData(['log', id], l)
      qc.invalidateQueries({ queryKey: ['logs'] })
      setRenaming(false)
    },
    onError: (e) => toast.error(e.message),
  })

  const lines = useMemo(() => {
    const all = text.split('\n')
    if (all[all.length - 1] === '') all.pop()
    return all.map((l, i) => ({ n: i + 1, text: l }))
  }, [text])
  const visible = useMemo(() => {
    if (!query) return lines
    const q = query.toLowerCase()
    return lines.filter((l) => l.text.toLowerCase().includes(q))
  }, [lines, query])

  const virtualizer = useVirtualizer({
    count: visible.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: () => ROW_HEIGHT,
    overscan: 30,
  })

  useEffect(() => {
    if (follow && visible.length > 0) virtualizer.scrollToIndex(visible.length - 1, { align: 'end' })
  }, [follow, visible.length, virtualizer])

  const onScroll = () => {
    const el = scrollRef.current
    if (!el) return
    const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < ROW_HEIGHT * 2
    if (atBottom !== follow) setFollow(atBottom)
  }

  const l = meta.data
  const live = l ? isLive(l.last_activity, now) : false

  return (
    <div className="mx-auto flex min-h-0 w-full max-w-6xl flex-1 flex-col gap-4">
      <div>
        <Button variant="ghost" size="sm" className="-ml-2.5" render={<Link to="/logs" />}>
          <ChevronLeft /> Games
        </Button>
      </div>

      <Card>
        <CardHeader>
          {l ? (
            <div className="flex flex-wrap items-center gap-x-6 gap-y-3">
              <div>
                <div className="flex items-center gap-2">
                  <h2 className="text-lg font-semibold">{gameTitle(l)}</h2>
                  <Button variant="ghost" size="icon" className="size-7" aria-label="Rename game" onClick={() => setRenaming(true)}>
                    <Pencil className="size-3.5" />
                  </Button>
                  {live ? (
                    <Badge variant="outline" className="gap-1.5 text-emerald-600 dark:text-emerald-400">
                      <span className="size-1.5 animate-pulse rounded-full bg-emerald-500" /> Live
                    </Badge>
                  ) : (
                    <Badge variant="secondary">Ended</Badge>
                  )}
                  {l.game_state && l.game_state !== 'live' && <Badge variant="outline">{l.game_state}</Badge>}
                </div>
                <p className="text-xs text-muted-foreground">
                  #{l.id}
                  {l.name && ` · ${prettyMap(l.game_map)}`} ·{' '}
                  <Link to={`/logs?server=${l.server_id}`} className="underline-offset-4 hover:text-foreground hover:underline">
                    {serverLabel(l)}
                  </Link>
                  {l.server_name && <span className="font-mono"> · {l.server_addr}</span>}
                </p>
              </div>
              <div className="flex items-center gap-3 text-xl font-semibold">
                <span className="text-sky-600 dark:text-sky-400">{l.team_ct || 'CT'}</span>
                <span className="rounded-md bg-muted px-3 py-1 font-mono tabular-nums">
                  {l.score_ct} : {l.score_t}
                </span>
                <span className="text-amber-600 dark:text-amber-400">{l.team_t || 'T'}</span>
              </div>
              <dl className="ml-auto grid grid-cols-3 gap-x-6 text-sm">
                <dt className="text-xs text-muted-foreground">Size</dt>
                <dt className="text-xs text-muted-foreground">Chunks</dt>
                <dt className="text-xs text-muted-foreground">Last activity</dt>
                <dd className="tabular-nums">{formatBytes(l.last_offset - l.start_offset)}</dd>
                <dd className="tabular-nums">{l.chunk_count}</dd>
                <dd>{timeAgo(l.last_activity, now)}</dd>
              </dl>
            </div>
          ) : meta.error ? (
            <p className="text-destructive">Could not load log: {meta.error.message}</p>
          ) : (
            <Skeleton className="h-12 w-full" />
          )}
          {l && l.gap_bytes > 0 && (
            <p className="text-sm text-destructive">
              {formatBytes(l.gap_bytes)} of this log never arrived from the server.
            </p>
          )}
        </CardHeader>
      </Card>

      <Card className="flex min-h-[420px] flex-1 flex-col gap-0 py-0">
        <div className="flex flex-wrap items-center gap-2 border-b p-3">
          <InputGroup className="max-w-xs">
            <InputGroupAddon>
              <Search />
            </InputGroupAddon>
            <InputGroupInput placeholder="Search log…" value={query} onChange={(e) => setQuery(e.target.value)} />
          </InputGroup>
          <span className="text-xs text-muted-foreground tabular-nums">
            {query ? `${visible.length} of ${lines.length} lines` : `${lines.length} lines`}
          </span>
          <div className="ml-auto flex items-center gap-2">
            {follow ? (
              <Badge variant="outline" className="gap-1">
                <ArrowDownToLine className="size-3" /> Following
              </Badge>
            ) : (
              <Button variant="outline" size="sm" onClick={() => setFollow(true)}>
                <Pause /> Paused · jump to end
              </Button>
            )}
            {l && <GameReceivers log={l} />}
            <Button variant="outline" size="sm" render={<a href={rawLogUrl(id)} />}>
              <Download /> Raw
            </Button>
          </div>
        </div>
        <CardContent className="relative min-h-0 flex-1 p-0">
          {loading ? (
            <div className="space-y-2 p-4">
              {Array.from({ length: 8 }, (_, i) => (
                <Skeleton key={i} className="h-4" style={{ width: `${60 + ((i * 37) % 40)}%` }} />
              ))}
            </div>
          ) : error ? (
            <p className="p-4 text-sm text-destructive">Could not load log text: {error}</p>
          ) : (
            <div ref={scrollRef} onScroll={onScroll} className="absolute inset-0 overflow-auto font-mono text-xs">
              <div style={{ height: virtualizer.getTotalSize(), position: 'relative', minWidth: 'max-content' }}>
                {virtualizer.getVirtualItems().map((row) => {
                  const line = visible[row.index]
                  return (
                    <div
                      key={row.key}
                      className={cn('absolute left-0 flex w-full items-center whitespace-pre hover:bg-muted/50', lineClass(line.text))}
                      style={{ height: ROW_HEIGHT, transform: `translateY(${row.start}px)` }}
                    >
                      <span className="sticky left-0 w-14 shrink-0 bg-card pr-3 text-right text-muted-foreground/60 select-none">
                        {line.n}
                      </span>
                      <span className="pr-4">
                        <Highlight text={line.text} query={query} />
                      </span>
                    </div>
                  )
                })}
              </div>
            </div>
          )}
        </CardContent>
      </Card>

      <RenameDialog
        open={renaming}
        onOpenChange={setRenaming}
        title="Name this game"
        description="Leave empty to show the map name."
        current={l?.name ?? ''}
        placeholder={l ? `${l.team_ct || 'CT'} vs ${l.team_t || 'T'}, ${prettyMap(l.game_map)}` : ''}
        pending={rename.isPending}
        onSave={(name) => rename.mutate(name)}
      />
    </div>
  )
}
