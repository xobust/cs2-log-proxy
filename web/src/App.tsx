import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ThemeProvider } from 'next-themes'
import { BrowserRouter, Route, Routes, useLocation } from 'react-router'
import { AppSidebar } from '@/components/app-sidebar'
import { CommandMenu } from '@/components/command-menu'
import { ConnectionStatus } from '@/components/connection-status'
import { ThemeToggle } from '@/components/theme-toggle'
import { Separator } from '@/components/ui/separator'
import { SidebarInset, SidebarProvider, SidebarTrigger } from '@/components/ui/sidebar'
import { Toaster } from '@/components/ui/sonner'
import { TooltipProvider } from '@/components/ui/tooltip'
import { LiveProvider } from '@/lib/live'
import { LogDetailPage } from '@/pages/log-detail'
import { LogsPage } from '@/pages/logs'
import { OverviewPage } from '@/pages/overview'
import { ReceiversPage } from '@/pages/receivers'
import { ServersPage } from '@/pages/servers'

const queryClient = new QueryClient({
  defaultOptions: { queries: { retry: 1, refetchOnWindowFocus: false } },
})

function title(pathname: string): string {
  if (pathname === '/') return 'Overview'
  if (pathname.startsWith('/logs/')) return 'Game'
  if (pathname.startsWith('/logs')) return 'Games'
  if (pathname.startsWith('/servers')) return 'Servers'
  if (pathname.startsWith('/receivers')) return 'Receivers'
  return 'Not found'
}

function Shell() {
  const { pathname } = useLocation()
  return (
    <SidebarProvider>
      <AppSidebar />
      <SidebarInset className="min-w-0">
        <header className="sticky top-0 z-10 flex h-14 shrink-0 items-center gap-2 border-b bg-background/80 px-4 backdrop-blur">
          <SidebarTrigger className="-ml-1" />
          <Separator orientation="vertical" className="mr-2 h-4!" />
          <h1 className="text-sm font-medium">{title(pathname)}</h1>
          <div className="ml-auto flex items-center gap-3">
            <ConnectionStatus />
            <ThemeToggle />
          </div>
        </header>
        <main className="flex min-h-0 flex-1 flex-col p-4 md:p-6">
          <Routes>
            <Route path="/" element={<OverviewPage />} />
            <Route path="/logs" element={<LogsPage />} />
            <Route path="/logs/:id" element={<LogDetailPage />} />
            <Route path="/servers" element={<ServersPage />} />
            <Route path="/receivers" element={<ReceiversPage />} />
            <Route path="*" element={<p className="text-muted-foreground">Page not found.</p>} />
          </Routes>
        </main>
      </SidebarInset>
      <CommandMenu />
    </SidebarProvider>
  )
}

export default function App() {
  return (
    <ThemeProvider attribute="class" defaultTheme="dark" enableSystem={false} disableTransitionOnChange>
      <QueryClientProvider client={queryClient}>
        <LiveProvider>
          <TooltipProvider>
            <BrowserRouter>
              <Shell />
            </BrowserRouter>
            <Toaster richColors />
          </TooltipProvider>
        </LiveProvider>
      </QueryClientProvider>
    </ThemeProvider>
  )
}
