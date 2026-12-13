import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { MoreHorizontal, Pencil, Plus, ScrollText, Trash2 } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { Link } from 'react-router'
import { toast } from 'sonner'
import { RenameDialog } from '@/components/rename-dialog'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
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
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { api, type Server } from '@/lib/api'
import { isLive, timeAgo } from '@/lib/format'
import { useNow } from '@/lib/hooks'

export function useServers() {
  return useQuery({ queryKey: ['servers'], queryFn: api.servers, refetchInterval: 5000 })
}

function AddServerDialog({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const qc = useQueryClient()
  const [form, setForm] = useState({ unique_token: '', name: '' })
  const [wasOpen, setWasOpen] = useState(false)
  if (open !== wasOpen) {
    setWasOpen(open)
    if (open) setForm({ unique_token: '', name: '' })
  }
  const add = useMutation({
    mutationFn: api.createServer,
    onSuccess: (s) => {
      qc.invalidateQueries({ queryKey: ['servers'] })
      toast.success(`Added ${s.name || s.unique_token}`)
      onOpenChange(false)
    },
    onError: (e) => toast.error(e.message),
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    add.mutate({ unique_token: form.unique_token.trim(), name: form.name.trim() })
  }
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <form onSubmit={submit} className="grid gap-4">
          <DialogHeader>
            <DialogTitle>Add server</DialogTitle>
            <DialogDescription>
              Add a server before it sends logs, so you can name it and pick it in receiver filters. Servers that aren't added here
              are added automatically when their first log arrives.
            </DialogDescription>
          </DialogHeader>
          <div className="grid gap-2">
            <Label htmlFor="s-name">Name</Label>
            <Input id="s-name" maxLength={100} value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} placeholder="EU #1" />
          </div>
          <div className="grid gap-2">
            <Label htmlFor="s-token">Unique token</Label>
            <Input
              id="s-token"
              required
              maxLength={128}
              className="font-mono"
              value={form.unique_token}
              onChange={(e) => setForm({ ...form, unique_token: e.target.value })}
            />
            <p className="text-xs text-muted-foreground">
              The <code className="font-mono">X-Server-Unique-Token</code> header the server sends. CS2 derives it from{' '}
              <code className="font-mono">logaddress_token_secret</code>, so it stays the same across restarts.
            </p>
          </div>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button type="submit" disabled={add.isPending}>
              {add.isPending ? 'Adding…' : 'Add server'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

export function ServersPage() {
  const now = useNow()
  const qc = useQueryClient()
  const { data = [], isLoading, error } = useServers()
  const [adding, setAdding] = useState(false)
  const [renaming, setRenaming] = useState<Server | null>(null)
  const [deleting, setDeleting] = useState<Server | null>(null)

  const rename = useMutation({
    mutationFn: ({ id, name }: { id: number; name: string }) => api.renameServer(id, name),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['servers'] })
      qc.invalidateQueries({ queryKey: ['logs'] })
      setRenaming(null)
    },
    onError: (e) => toast.error(e.message),
  })
  const remove = useMutation({
    mutationFn: (s: Server) => api.deleteServer(s.id),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['servers'] })
      setDeleting(null)
    },
    onError: (e) => toast.error(e.message),
  })

  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-4">
      <Card>
        <CardHeader>
          <CardTitle>Servers</CardTitle>
          <CardDescription>
            A server is identified by its unique token, so its games stay together across restarts. Name servers to find their games
            and to choose them in receiver filters.
          </CardDescription>
          <div className="col-start-2 row-span-2 row-start-1 self-start justify-self-end">
            <Button onClick={() => setAdding(true)}>
              <Plus /> Add server
            </Button>
          </div>
        </CardHeader>
      </Card>

      <Card className="overflow-hidden py-0">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead className="pl-4">Name</TableHead>
              <TableHead>Unique token</TableHead>
              <TableHead>Address</TableHead>
              <TableHead className="text-right">Games</TableHead>
              <TableHead>Last seen</TableHead>
              <TableHead className="w-10" />
            </TableRow>
          </TableHeader>
          <TableBody>
            {isLoading && (
              <TableRow>
                <TableCell colSpan={6} className="pl-4">
                  <Skeleton className="h-8 w-full" />
                </TableCell>
              </TableRow>
            )}
            {error && (
              <TableRow>
                <TableCell colSpan={6} className="py-10 text-center text-destructive">
                  Could not load servers: {error.message}
                </TableCell>
              </TableRow>
            )}
            {!isLoading && !error && data.length === 0 && (
              <TableRow>
                <TableCell colSpan={6} className="py-12 text-center text-muted-foreground">
                  No servers yet. They appear when their first log arrives, or add one now.
                </TableCell>
              </TableRow>
            )}
            {data.map((s) => (
              <TableRow key={s.id}>
                <TableCell className="pl-4">
                  <div className="flex items-center gap-2">
                    {s.name ? <span className="font-medium">{s.name}</span> : <span className="text-muted-foreground italic">Unnamed</span>}
                    {s.last_seen && isLive(s.last_seen, now) && <span className="size-1.5 rounded-full bg-emerald-500" title="Sending logs" />}
                    {!s.auto_added && (
                      <Badge variant="outline" className="text-xs">
                        added by hand
                      </Badge>
                    )}
                  </div>
                </TableCell>
                <TableCell>
                  <Tooltip>
                    <TooltipTrigger render={<span className="block max-w-48 truncate font-mono text-xs" />}>{s.unique_token}</TooltipTrigger>
                    <TooltipContent className="font-mono">{s.unique_token}</TooltipContent>
                  </Tooltip>
                </TableCell>
                <TableCell className="font-mono text-xs">{s.server_addr || '—'}</TableCell>
                <TableCell className="text-right tabular-nums">
                  {s.log_count > 0 ? (
                    <Link className="underline-offset-4 hover:underline" to={`/logs?server=${s.id}`}>
                      {s.log_count}
                    </Link>
                  ) : (
                    0
                  )}
                </TableCell>
                <TableCell className="text-muted-foreground">{s.last_seen ? timeAgo(s.last_seen, now) : 'waiting for logs'}</TableCell>
                <TableCell>
                  <DropdownMenu>
                    <DropdownMenuTrigger render={<Button variant="ghost" size="icon" aria-label={`Actions for ${s.name || s.unique_token}`} />}>
                      <MoreHorizontal />
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end">
                      <DropdownMenuItem onClick={() => setRenaming(s)}>
                        <Pencil /> Rename
                      </DropdownMenuItem>
                      {s.log_count > 0 && (
                        <DropdownMenuItem render={<Link to={`/logs?server=${s.id}`} />}>
                          <ScrollText /> Show games
                        </DropdownMenuItem>
                      )}
                      {s.log_count === 0 && !s.last_seen && (
                        <>
                          <DropdownMenuSeparator />
                          <DropdownMenuItem variant="destructive" onClick={() => setDeleting(s)}>
                            <Trash2 /> Delete
                          </DropdownMenuItem>
                        </>
                      )}
                    </DropdownMenuContent>
                  </DropdownMenu>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </Card>

      <AddServerDialog open={adding} onOpenChange={setAdding} />
      <RenameDialog
        open={renaming !== null}
        onOpenChange={(o) => !o && setRenaming(null)}
        title="Rename server"
        current={renaming?.name ?? ''}
        placeholder={renaming?.server_addr || 'EU #1'}
        pending={rename.isPending}
        onSave={(name) => renaming && rename.mutate({ id: renaming.id, name })}
      />
      <Dialog open={deleting !== null} onOpenChange={(o) => !o && setDeleting(null)}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle>Delete {deleting?.name || 'server'}?</DialogTitle>
            <DialogDescription>It is removed from receiver filters. If it sends logs later, it is added again automatically.</DialogDescription>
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
