import {
  type ColumnDef,
  flexRender,
  getCoreRowModel,
  getFilteredRowModel,
  getPaginationRowModel,
  getSortedRowModel,
  type SortingState,
  useReactTable,
} from '@tanstack/react-table'
import { ArrowDown, ArrowUp, ArrowUpDown, Search, X } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { InputGroup, InputGroupAddon, InputGroupInput } from '@/components/ui/input-group'
import { Skeleton } from '@/components/ui/skeleton'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import type { LogSummary } from '@/lib/api'
import { formatBytes, gameTitle, isLive, prettyMap, serverLabel, timeAgo } from '@/lib/format'
import { useLogs, useNow } from '@/lib/hooks'

function SortHeader({ label, column }: { label: string; column: { getIsSorted: () => false | 'asc' | 'desc'; toggleSorting: (desc?: boolean) => void } }) {
  const sorted = column.getIsSorted()
  const Icon = sorted === 'asc' ? ArrowUp : sorted === 'desc' ? ArrowDown : ArrowUpDown
  return (
    <Button variant="ghost" size="sm" className="-ml-2.5" onClick={() => column.toggleSorting(sorted === 'asc')}>
      {label}
      <Icon className="size-3.5 text-muted-foreground" />
    </Button>
  )
}

export function LogsPage() {
  const now = useNow()
  const navigate = useNavigate()
  const { data: all = [], isLoading, error } = useLogs()
  const [params, setParams] = useSearchParams()
  const serverFilter = Number(params.get('server')) || null
  const data = useMemo(() => (serverFilter ? all.filter((l) => l.server_id === serverFilter) : all), [all, serverFilter])
  const filterServerName = serverFilter ? serverLabel(all.find((l) => l.server_id === serverFilter) ?? { server_addr: '' }) : ''

  const [sorting, setSorting] = useState<SortingState>([{ id: 'last_activity', desc: true }])
  const [filter, setFilter] = useState('')

  const columns = useMemo<ColumnDef<LogSummary>[]>(
    () => [
      {
        id: 'status',
        header: '',
        cell: ({ row }) =>
          isLive(row.original.last_activity, now) ? (
            <Badge variant="outline" className="gap-1.5 text-emerald-600 dark:text-emerald-400">
              <span className="size-1.5 rounded-full bg-emerald-500" />
              Live
            </Badge>
          ) : (
            <Badge variant="secondary">Ended</Badge>
          ),
      },
      {
        id: 'game',
        accessorFn: (l) => `${l.name} ${l.game_map}`,
        header: ({ column }) => <SortHeader label="Game" column={column} />,
        sortingFn: (a, b) => gameTitle(a.original).localeCompare(gameTitle(b.original)),
        cell: ({ row }) => (
          <div className="flex flex-col">
            <span className="font-medium">{gameTitle(row.original)}</span>
            {row.original.name && <span className="text-xs text-muted-foreground">{prettyMap(row.original.game_map)}</span>}
          </div>
        ),
      },
      {
        id: 'match',
        header: 'Match',
        accessorFn: (l) => `${l.team_ct} ${l.team_t}`,
        cell: ({ row }) => {
          const l = row.original
          return (
            <span className="whitespace-nowrap">
              <span className="text-sky-600 dark:text-sky-400">{l.team_ct || 'CT'}</span>
              <span className="mx-2 font-mono font-semibold tabular-nums">
                {l.score_ct} : {l.score_t}
              </span>
              <span className="text-amber-600 dark:text-amber-400">{l.team_t || 'T'}</span>
            </span>
          )
        },
      },
      {
        id: 'server',
        header: 'Server',
        accessorFn: (l) => `${l.server_name} ${l.server_addr}`,
        cell: ({ row }) => (
          <div className="flex flex-col">
            <span className={row.original.server_name ? 'font-medium' : 'font-mono text-xs'}>{serverLabel(row.original)}</span>
            {row.original.server_name && <span className="font-mono text-xs text-muted-foreground">{row.original.server_addr}</span>}
          </div>
        ),
      },
      {
        id: 'size',
        accessorFn: (l) => l.last_offset - l.start_offset,
        header: ({ column }) => <SortHeader label="Size" column={column} />,
        cell: ({ getValue, row }) => (
          <span className="tabular-nums">
            {formatBytes(getValue<number>())}
            {row.original.gap_bytes > 0 && (
              <Badge variant="destructive" className="ml-2">
                gap
              </Badge>
            )}
          </span>
        ),
      },
      {
        accessorKey: 'chunk_count',
        header: ({ column }) => <SortHeader label="Chunks" column={column} />,
        cell: ({ getValue }) => <span className="tabular-nums">{getValue<number>()}</span>,
      },
      {
        accessorKey: 'last_activity',
        header: ({ column }) => <SortHeader label="Last activity" column={column} />,
        cell: ({ getValue }) => <span className="text-muted-foreground">{timeAgo(getValue<string>(), now)}</span>,
      },
    ],
    [now],
  )

  const table = useReactTable({
    data,
    columns,
    state: { sorting, globalFilter: filter },
    onSortingChange: setSorting,
    onGlobalFilterChange: setFilter,
    getCoreRowModel: getCoreRowModel(),
    getSortedRowModel: getSortedRowModel(),
    getFilteredRowModel: getFilteredRowModel(),
    getPaginationRowModel: getPaginationRowModel(),
    initialState: { pagination: { pageSize: 25 } },
    autoResetPageIndex: false,
  })

  return (
    <div className="mx-auto flex w-full max-w-6xl flex-col gap-4">
      <div className="flex flex-wrap items-center gap-3">
        <InputGroup className="max-w-sm">
          <InputGroupAddon>
            <Search />
          </InputGroupAddon>
          <InputGroupInput placeholder="Filter by name, map, team or server…" value={filter} onChange={(e) => setFilter(e.target.value)} />
        </InputGroup>
        {serverFilter && (
          <Badge variant="secondary" className="h-7 gap-1 pr-1">
            Server: {filterServerName}
            <Button variant="ghost" size="icon" className="size-5" aria-label="Show all servers" onClick={() => setParams({})}>
              <X />
            </Button>
          </Badge>
        )}
        <span className="ml-auto text-sm text-muted-foreground">
          {table.getFilteredRowModel().rows.length} games
        </span>
      </div>

      <Card className="overflow-hidden py-0">
        <Table>
          <TableHeader>
            {table.getHeaderGroups().map((hg) => (
              <TableRow key={hg.id}>
                {hg.headers.map((h) => (
                  <TableHead key={h.id} className="first:pl-4">
                    {h.isPlaceholder ? null : flexRender(h.column.columnDef.header, h.getContext())}
                  </TableHead>
                ))}
              </TableRow>
            ))}
          </TableHeader>
          <TableBody>
            {isLoading &&
              Array.from({ length: 6 }, (_, i) => (
                <TableRow key={i}>
                  <TableCell colSpan={columns.length} className="pl-4">
                    <Skeleton className="h-6 w-full" />
                  </TableCell>
                </TableRow>
              ))}
            {error && (
              <TableRow>
                <TableCell colSpan={columns.length} className="py-10 text-center text-destructive">
                  Could not load games: {error.message}
                </TableCell>
              </TableRow>
            )}
            {!isLoading && !error && table.getRowModel().rows.length === 0 && (
              <TableRow>
                <TableCell colSpan={columns.length} className="py-10 text-center text-muted-foreground">
                  {filter ? 'No games match the filter.' : 'No games yet. Point a CS2 server or the simulator at /ingest.'}
                </TableCell>
              </TableRow>
            )}
            {table.getRowModel().rows.map((row) => (
              <TableRow
                key={row.id}
                className="cursor-pointer"
                tabIndex={0}
                onClick={() => navigate(`/logs/${row.original.id}`)}
                onKeyDown={(e) => e.key === 'Enter' && navigate(`/logs/${row.original.id}`)}
              >
                {row.getVisibleCells().map((cell) => (
                  <TableCell key={cell.id} className="first:pl-4">
                    {flexRender(cell.column.columnDef.cell, cell.getContext())}
                  </TableCell>
                ))}
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </Card>

      {table.getPageCount() > 1 && (
        <div className="flex items-center justify-end gap-2 text-sm">
          <span className="text-muted-foreground">
            Page {table.getState().pagination.pageIndex + 1} of {table.getPageCount()}
          </span>
          <Button variant="outline" size="sm" onClick={() => table.previousPage()} disabled={!table.getCanPreviousPage()}>
            Previous
          </Button>
          <Button variant="outline" size="sm" onClick={() => table.nextPage()} disabled={!table.getCanNextPage()}>
            Next
          </Button>
        </div>
      )}
    </div>
  )
}
