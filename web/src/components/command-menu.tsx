import { Gauge, ScrollText, Send, Server } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useNavigate } from 'react-router'
import {
  Command,
  CommandDialog,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from '@/components/ui/command'
import { gameTitle } from '@/lib/format'
import { useLogs } from '@/lib/hooks'

export function CommandMenu() {
  const [open, setOpen] = useState(false)
  const navigate = useNavigate()
  const { data: logs = [] } = useLogs()

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'k' && (e.metaKey || e.ctrlKey)) {
        e.preventDefault()
        setOpen((o) => !o)
      }
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [])

  const go = (to: string) => {
    setOpen(false)
    navigate(to)
  }

  return (
    <CommandDialog open={open} onOpenChange={setOpen} title="Search" description="Jump to a page or game">
      <Command>
        <CommandInput placeholder="Search pages, games, maps, teams, servers…" />
        <CommandList>
          <CommandEmpty>No results.</CommandEmpty>
          <CommandGroup heading="Pages">
            <CommandItem onSelect={() => go('/')}>
              <Gauge /> Overview
            </CommandItem>
            <CommandItem onSelect={() => go('/logs')}>
              <ScrollText /> Games
            </CommandItem>
            <CommandItem onSelect={() => go('/servers')}>
              <Server /> Servers
            </CommandItem>
            <CommandItem onSelect={() => go('/receivers')}>
              <Send /> Receivers
            </CommandItem>
          </CommandGroup>
          <CommandGroup heading="Recent games">
            {logs.slice(0, 50).map((l) => (
              <CommandItem
                key={l.id}
                value={`${l.id} ${l.name} ${l.game_map} ${l.team_ct} ${l.team_t} ${l.server_name} ${l.server_addr}`}
                onSelect={() => go(`/logs/${l.id}`)}
              >
                <ScrollText />
                <span className="font-medium">{gameTitle(l)}</span>
                <span className="text-muted-foreground">
                  {l.team_ct || 'CT'} {l.score_ct}:{l.score_t} {l.team_t || 'T'}
                </span>
                <span className="ml-auto font-mono text-xs text-muted-foreground">#{l.id}</span>
              </CommandItem>
            ))}
          </CommandGroup>
        </CommandList>
      </Command>
    </CommandDialog>
  )
}
