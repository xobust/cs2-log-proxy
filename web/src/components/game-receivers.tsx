import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Send } from 'lucide-react'
import { Link } from 'react-router'
import { toast } from 'sonner'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Popover, PopoverContent, PopoverDescription, PopoverHeader, PopoverTitle, PopoverTrigger } from '@/components/ui/popover'
import { api, type LogReceiver, type LogSummary } from '@/lib/api'
import { formatBytes } from '@/lib/format'

function progress(r: LogReceiver, log: LogSummary): string {
  if (!r.auto && !r.manual) return 'Not sent'
  const sent = (r.position ?? log.start_offset) - log.start_offset
  const total = log.last_offset - log.start_offset
  if (sent >= total) return 'All sent'
  if (r.last_error) return `Failing: ${r.last_error}`
  return `${formatBytes(sent)} of ${formatBytes(total)} sent`
}

function reason(r: LogReceiver): string {
  if (r.auto) return r.mode === 'all' ? 'gets every game' : 'gets this server'
  if (r.manual) return 'added by hand'
  return r.mode === 'manual' ? 'only games added by hand' : r.mode === 'servers' ? 'other servers only' : 'started before this game'
}

/** Lists receivers for one game and lets a person add or remove it by hand. */
export function GameReceivers({ log }: { log: LogSummary }) {
  const qc = useQueryClient()
  const key = ['log-receivers', log.id]
  const { data = [], isLoading } = useQuery({ queryKey: key, queryFn: () => api.logReceivers(log.id), refetchInterval: 3000 })
  const sending = data.filter((r) => r.enabled && (r.auto || r.manual)).length

  const toggle = useMutation({
    mutationFn: (r: LogReceiver) => (r.manual ? api.removeLogFromReceiver(r.receiver_id, log.id) : api.addLogToReceiver(r.receiver_id, log.id)),
    onSuccess: (_, r) => {
      qc.invalidateQueries({ queryKey: key })
      qc.invalidateQueries({ queryKey: ['receivers'] })
      toast.success(r.manual ? `Removed from ${r.name}` : `Sending to ${r.name}`)
    },
    onError: (e) => toast.error(e.message),
  })

  return (
    <Popover>
      <PopoverTrigger render={<Button variant="outline" size="sm" />}>
        <Send /> Receivers
        {sending > 0 && (
          <Badge variant="secondary" className="ml-0.5 h-4 px-1.5 tabular-nums">
            {sending}
          </Badge>
        )}
      </PopoverTrigger>
      <PopoverContent align="end" className="w-96">
        <PopoverHeader>
          <PopoverTitle>Send this game to</PopoverTitle>
          <PopoverDescription>A receiver added by hand gets the whole game from the start, whatever its mode.</PopoverDescription>
        </PopoverHeader>
        {isLoading ? null : data.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            No receivers yet.{' '}
            <Link to="/receivers" className="underline underline-offset-4">
              Add one
            </Link>
            .
          </p>
        ) : (
          <ul className="-mx-1 grid gap-1">
            {data.map((r) => {
              const id = `game-receiver-${r.receiver_id}`
              return (
                <li key={r.receiver_id} className="flex items-start gap-3 rounded-md px-1 py-1.5">
                  <Checkbox
                    id={id}
                    className="mt-0.5"
                    checked={r.auto || r.manual}
                    disabled={(r.auto && !r.manual) || toggle.isPending}
                    onCheckedChange={() => toggle.mutate(r)}
                  />
                  <label htmlFor={id} className="grid min-w-0 flex-1 gap-0.5 text-sm">
                    <span className="flex items-center gap-2 font-medium">
                      {r.name}
                      {!r.enabled && <Badge variant="secondary">Paused</Badge>}
                    </span>
                    <span className="truncate text-xs text-muted-foreground">
                      {reason(r)} · {progress(r, log)}
                    </span>
                  </label>
                </li>
              )
            })}
          </ul>
        )}
      </PopoverContent>
    </Popover>
  )
}
