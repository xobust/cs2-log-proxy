import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { MoreHorizontal, Pencil, Plus, Trash2 } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { toast } from 'sonner'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Skeleton } from '@/components/ui/skeleton'
import { Switch } from '@/components/ui/switch'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { api, type Receiver, type ReceiverInput } from '@/lib/api'
import { formatBytes, timeAgo } from '@/lib/format'
import { useNow } from '@/lib/hooks'

export function ReceiverStatusBadge({ receiver: r }: { receiver: Receiver }) {
  if (!r.enabled) return <Badge variant="secondary">Paused</Badge>
  if (r.last_error && r.lag_bytes > 0) {
    return (
      <Tooltip>
        <TooltipTrigger render={<Badge variant="destructive">Failing</Badge>} />
        <TooltipContent>{r.last_error}</TooltipContent>
      </Tooltip>
    )
  }
  if (r.lag_bytes > 0) {
    return (
      <Badge variant="outline" className="text-amber-600 dark:text-amber-400">
        {r.delay_seconds > 0 ? 'Delayed' : 'Catching up'}
      </Badge>
    )
  }
  return (
    <Badge variant="outline" className="text-emerald-600 dark:text-emerald-400">
      In sync
    </Badge>
  )
}

const empty: ReceiverInput = { name: '', url: '', delay_seconds: 0, enabled: true }

function ReceiverDialog({
  open,
  onOpenChange,
  editing,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  editing: Receiver | null
}) {
  const qc = useQueryClient()
  const [form, setForm] = useState<ReceiverInput>(empty)
  const [prevKey, setPrevKey] = useState<string | null>(null)
  // Reset the form whenever the dialog opens for a different receiver.
  const key = open ? String(editing?.id ?? 'new') : null
  if (key !== prevKey) {
    setPrevKey(key)
    if (key) setForm(editing ? { name: editing.name, url: editing.url, delay_seconds: editing.delay_seconds, enabled: editing.enabled } : empty)
  }

  const save = useMutation({
    mutationFn: (input: ReceiverInput) => (editing ? api.updateReceiver(editing.id, input) : api.createReceiver(input)),
    onSuccess: (r) => {
      qc.invalidateQueries({ queryKey: ['receivers'] })
      toast.success(editing ? `Saved ${r.name}` : `Added ${r.name}`)
      onOpenChange(false)
    },
    onError: (e) => toast.error(e.message),
  })

  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate(form)
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <form onSubmit={submit} className="grid gap-4">
          <DialogHeader>
            <DialogTitle>{editing ? 'Edit receiver' : 'Add receiver'}</DialogTitle>
            <DialogDescription>
              Logs are forwarded with their original CS2 headers, so the receiver sees them exactly as if the game server sent them.
              {!editing && ' A new receiver gets logs that start after it is added.'}
            </DialogDescription>
          </DialogHeader>
          <div className="grid gap-2">
            <Label htmlFor="r-name">Name</Label>
            <Input id="r-name" required value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} placeholder="Stats service" />
          </div>
          <div className="grid gap-2">
            <Label htmlFor="r-url">URL</Label>
            <Input
              id="r-url"
              required
              type="url"
              value={form.url}
              onChange={(e) => setForm({ ...form, url: e.target.value })}
              placeholder="https://example.com/cs2/logs"
            />
          </div>
          <div className="grid gap-2">
            <Label htmlFor="r-delay">Delay (seconds)</Label>
            <Input
              id="r-delay"
              type="number"
              min={0}
              max={86400}
              value={form.delay_seconds}
              onChange={(e) => setForm({ ...form, delay_seconds: Number(e.target.value) })}
            />
            <p className="text-xs text-muted-foreground">Hold logs back, e.g. for a broadcast delay. 0 forwards immediately.</p>
          </div>
          <div className="flex items-center gap-3">
            <Switch id="r-enabled" checked={form.enabled} onCheckedChange={(v) => setForm({ ...form, enabled: v })} />
            <Label htmlFor="r-enabled">Enabled</Label>
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button type="submit" disabled={save.isPending}>
              {save.isPending ? 'Saving…' : editing ? 'Save' : 'Add receiver'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

export function ReceiversPage() {
  const now = useNow()
  const qc = useQueryClient()
  const { data = [], isLoading, error } = useQuery({ queryKey: ['receivers'], queryFn: api.receivers, refetchInterval: 2000 })
  const [dialogOpen, setDialogOpen] = useState(false)
  const [editing, setEditing] = useState<Receiver | null>(null)
  const [deleting, setDeleting] = useState<Receiver | null>(null)

  const toggle = useMutation({
    mutationFn: (r: Receiver) =>
      api.updateReceiver(r.id, { name: r.name, url: r.url, delay_seconds: r.delay_seconds, enabled: !r.enabled }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['receivers'] }),
    onError: (e) => toast.error(e.message),
  })
  const remove = useMutation({
    mutationFn: (r: Receiver) => api.deleteReceiver(r.id),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['receivers'] })
      toast.success(`Deleted ${deleting?.name}`)
      setDeleting(null)
    },
    onError: (e) => toast.error(e.message),
  })

  const openNew = () => {
    setEditing(null)
    setDialogOpen(true)
  }

  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-4">
      <Card>
        <CardHeader>
          <CardTitle>Receivers</CardTitle>
          <CardDescription>
            Downstream services that get a copy of every log. Each one has its own cursor in Postgres, so a slow or failing receiver
            never holds up ingest or other receivers, and forwarding resumes where it stopped after a failover.
          </CardDescription>
          <div className="col-start-2 row-span-2 row-start-1 self-start justify-self-end">
            <Button onClick={openNew}>
              <Plus /> Add receiver
            </Button>
          </div>
        </CardHeader>
      </Card>

      <Card className="overflow-hidden py-0">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead className="pl-4">Name</TableHead>
              <TableHead>Status</TableHead>
              <TableHead className="text-right">Lag</TableHead>
              <TableHead className="text-right">Pending logs</TableHead>
              <TableHead>Delay</TableHead>
              <TableHead>Last forward</TableHead>
              <TableHead>Enabled</TableHead>
              <TableHead className="w-10" />
            </TableRow>
          </TableHeader>
          <TableBody>
            {isLoading && (
              <TableRow>
                <TableCell colSpan={8} className="pl-4">
                  <Skeleton className="h-8 w-full" />
                </TableCell>
              </TableRow>
            )}
            {error && (
              <TableRow>
                <TableCell colSpan={8} className="py-10 text-center text-destructive">
                  Could not load receivers: {error.message}
                </TableCell>
              </TableRow>
            )}
            {!isLoading && !error && data.length === 0 && (
              <TableRow>
                <TableCell colSpan={8} className="py-12 text-center">
                  <p className="text-muted-foreground">No receivers yet.</p>
                  <Button variant="outline" size="sm" className="mt-3" onClick={openNew}>
                    <Plus /> Add your first receiver
                  </Button>
                </TableCell>
              </TableRow>
            )}
            {data.map((r) => (
              <TableRow key={r.id}>
                <TableCell className="pl-4">
                  <div className="font-medium">{r.name}</div>
                  <div className="max-w-xs truncate font-mono text-xs text-muted-foreground">{r.url}</div>
                </TableCell>
                <TableCell>
                  <ReceiverStatusBadge receiver={r} />
                </TableCell>
                <TableCell className="text-right tabular-nums">{formatBytes(r.lag_bytes)}</TableCell>
                <TableCell className="text-right tabular-nums">{r.pending_logs}</TableCell>
                <TableCell className="tabular-nums">{r.delay_seconds > 0 ? `${r.delay_seconds}s` : '—'}</TableCell>
                <TableCell className="text-muted-foreground">{timeAgo(r.last_forward, now)}</TableCell>
                <TableCell>
                  <Switch checked={r.enabled} onCheckedChange={() => toggle.mutate(r)} aria-label={`Enable ${r.name}`} />
                </TableCell>
                <TableCell>
                  <DropdownMenu>
                    <DropdownMenuTrigger render={<Button variant="ghost" size="icon" aria-label={`Actions for ${r.name}`} />}>
                      <MoreHorizontal />
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end">
                      <DropdownMenuItem
                        onClick={() => {
                          setEditing(r)
                          setDialogOpen(true)
                        }}
                      >
                        <Pencil /> Edit
                      </DropdownMenuItem>
                      <DropdownMenuSeparator />
                      <DropdownMenuItem variant="destructive" onClick={() => setDeleting(r)}>
                        <Trash2 /> Delete
                      </DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </Card>

      <ReceiverDialog open={dialogOpen} onOpenChange={setDialogOpen} editing={editing} />

      <Dialog open={deleting !== null} onOpenChange={(o) => !o && setDeleting(null)}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle>Delete {deleting?.name}?</DialogTitle>
            <DialogDescription>Forwarding stops immediately and its progress is discarded. This can't be undone.</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setDeleting(null)}>
              Cancel
            </Button>
            <Button variant="destructive" disabled={remove.isPending} onClick={() => deleting && remove.mutate(deleting)}>
              Delete
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  )
}
