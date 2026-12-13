import { useLiveStatus } from '@/lib/live'
import { cn } from '@/lib/utils'

const labels = { connected: 'Live', connecting: 'Connecting', disconnected: 'Reconnecting' } as const

export function ConnectionStatus() {
  const { status } = useLiveStatus()
  return (
    <div className="flex items-center gap-2 text-xs text-muted-foreground" role="status">
      <span className="relative flex size-2">
        {status === 'connected' && (
          <span className="absolute inline-flex size-full animate-ping rounded-full bg-emerald-500 opacity-60" />
        )}
        <span
          className={cn(
            'relative inline-flex size-2 rounded-full',
            status === 'connected' && 'bg-emerald-500',
            status === 'connecting' && 'bg-amber-500',
            status === 'disconnected' && 'bg-red-500',
          )}
        />
      </span>
      {labels[status]}
    </div>
  )
}
