import { useQuery } from '@tanstack/react-query'
import { Crown, Database, Radio, Server, Zap } from 'lucide-react'
import type { ReactNode } from 'react'
import { Link } from 'react-router'
import { Badge } from '@/components/ui/badge'
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'
import { api } from '@/lib/api'
import { formatBytes, gameTitle, isLive, prettyMap, timeAgo } from '@/lib/format'
import { useLogs, useNow } from '@/lib/hooks'
import { ReceiverStatusBadge } from './receivers'

function Stat({ title, value, hint, icon }: { title: string; value: ReactNode; hint: ReactNode; icon: ReactNode }) {
  return (
    <Card>
      <CardHeader>
        <CardDescription>{title}</CardDescription>
        <CardTitle className="text-2xl font-semibold tabular-nums">{value}</CardTitle>
        <CardAction className="text-muted-foreground [&>svg]:size-4">{icon}</CardAction>
      </CardHeader>
      <CardContent className="text-xs text-muted-foreground">{hint}</CardContent>
    </Card>
  )
}

export function OverviewPage() {
  const now = useNow()
  const stats = useQuery({ queryKey: ['stats'], queryFn: api.stats, refetchInterval: 2000 })
  const receivers = useQuery({ queryKey: ['receivers'], queryFn: api.receivers, refetchInterval: 3000 })
  const { data: logs = [] } = useLogs()
  const s = stats.data
  const live = logs.filter((l) => isLive(l.last_activity, now))
  const heartbeatAge = s?.leader_heartbeat ? (now - new Date(s.leader_heartbeat).getTime()) / 1000 : Infinity

  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-6">
      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
        {s ? (
          <>
            <Stat title="Active servers" value={s.active_servers} hint="Sent logs in the last 5 minutes" icon={<Server />} />
            <Stat title="Live matches" value={live.length} hint={`${s.active_logs} logs active in the last 5 minutes`} icon={<Radio />} />
            <Stat
              title="Ingest rate"
              value={`${Math.round(s.chunks_per_minute / 60)}/s`}
              hint={`${formatBytes(Math.round(s.bytes_per_minute / 60))}/s · ${s.chunks_per_minute} chunks last minute`}
              icon={<Zap />}
            />
            <Stat title="Stored" value={formatBytes(s.total_bytes)} hint={`${s.total_logs} logs in Postgres`} icon={<Database />} />
          </>
        ) : (
          Array.from({ length: 4 }, (_, i) => <Skeleton key={i} className="h-28 rounded-xl" />)
        )}
      </div>

      <div className="grid gap-4 lg:grid-cols-3">
        <Card className="lg:col-span-2">
          <CardHeader>
            <CardTitle>Live matches</CardTitle>
            <CardDescription>Updated in real time over the websocket</CardDescription>
            <CardAction>
              <Link to="/logs" className="text-sm text-muted-foreground hover:text-foreground">
                All games →
              </Link>
            </CardAction>
          </CardHeader>
          <CardContent>
            {live.length === 0 ? (
              <p className="py-8 text-center text-sm text-muted-foreground">
                No live matches. Start the simulator to send some logs.
              </p>
            ) : (
              <ul className="divide-y">
                {live.slice(0, 8).map((l) => (
                  <li key={l.id}>
                    <Link to={`/logs/${l.id}`} className="-mx-2 flex items-center gap-3 rounded-md px-2 py-2.5 hover:bg-muted/50">
                      <span className="size-2 shrink-0 rounded-full bg-emerald-500" aria-hidden />
                      <span className="w-32 shrink-0 truncate font-medium" title={l.name ? `${l.name} · ${prettyMap(l.game_map)}` : undefined}>{gameTitle(l)}</span>
                      <span className="min-w-0 flex-1 truncate text-sm">
                        <span className="text-sky-600 dark:text-sky-400">{l.team_ct || 'CT'}</span>
                        <span className="mx-2 font-mono font-semibold tabular-nums">
                          {l.score_ct} : {l.score_t}
                        </span>
                        <span className="text-amber-600 dark:text-amber-400">{l.team_t || 'T'}</span>
                      </span>
                      <span className="hidden text-xs text-muted-foreground sm:inline">{formatBytes(l.last_offset - l.start_offset)}</span>
                      <span className="w-16 text-right text-xs text-muted-foreground">{timeAgo(l.last_activity, now)}</span>
                    </Link>
                  </li>
                ))}
              </ul>
            )}
          </CardContent>
        </Card>

        <div className="flex flex-col gap-4">
          <Card>
            <CardHeader>
              <CardTitle>Cluster</CardTitle>
              <CardDescription>Instances share all state through Postgres</CardDescription>
            </CardHeader>
            <CardContent className="space-y-3 text-sm">
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground">Forwarder leader</span>
                <span className="flex items-center gap-1.5 font-mono">
                  <Crown className="size-3.5 text-amber-500" />
                  {s?.forwarder_leader || '—'}
                </span>
              </div>
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground">Leader heartbeat</span>
                {heartbeatAge < 10 ? (
                  <Badge variant="outline" className="text-emerald-600 dark:text-emerald-400">
                    {timeAgo(s?.leader_heartbeat, now)}
                  </Badge>
                ) : (
                  <Badge variant="destructive">{s?.leader_heartbeat ? timeAgo(s.leader_heartbeat, now) : 'none'}</Badge>
                )}
              </div>
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground">Leader since</span>
                <span>{timeAgo(s?.leader_since, now)}</span>
              </div>
              <div className="flex items-center justify-between gap-2">
                <span className="text-muted-foreground">This page served by</span>
                <span className="font-mono">{s?.instance ?? '—'}</span>
              </div>
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle>Receivers</CardTitle>
              <CardAction>
                <Link to="/receivers" className="text-sm text-muted-foreground hover:text-foreground">
                  Manage →
                </Link>
              </CardAction>
            </CardHeader>
            <CardContent>
              {(receivers.data ?? []).length === 0 ? (
                <p className="text-sm text-muted-foreground">No receivers configured.</p>
              ) : (
                <ul className="space-y-2 text-sm">
                  {receivers.data!.map((r) => (
                    <li key={r.id} className="flex items-center justify-between gap-2">
                      <span className="truncate">{r.name}</span>
                      <ReceiverStatusBadge receiver={r} />
                    </li>
                  ))}
                </ul>
              )}
            </CardContent>
          </Card>
        </div>
      </div>
    </div>
  )
}
