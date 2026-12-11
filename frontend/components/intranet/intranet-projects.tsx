"use client"

import { useState } from "react"
import Link from "next/link"
import { Button } from "@/components/ui/button"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Skeleton } from "@/components/ui/skeleton"
import { TablePagination } from "@/components/ai/artex/table-pagination"
import { AppErrorState } from "@/components/shared/feedback/app-error-state"
import { useIntranetProjects } from "@/hooks/use-intranet"
import { normalizeError } from "@/lib/errors/normalize-error"
import { IntranetOrganizationSelect } from "./intranet-selectors"
import { IntranetProjectDialog } from "./intranet-project-dialog"

export function IntranetProjects() {
  const [org, setOrg] = useState(0)
  const [page, setPage] = useState(1)
  const [size, setSize] = useState(20)
  const [dialogId, setDialogId] = useState<string | null>(null)
  const query = useIntranetProjects(page, size, org)
  const selected = query.data?.projects.find(project => project.id === dialogId)

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <IntranetOrganizationSelect all value={org} onChange={id => { setOrg(id); setPage(1) }} />
        <Button size="sm" onClick={() => setDialogId("create")}>创建项目</Button>
      </div>
      {query.error ? <AppErrorState error={normalizeError(query.error)} onRetry={query.refetch} /> : !query.data ? <Skeleton className="h-64 w-full" /> : (
        <div className="overflow-hidden rounded-lg border">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>项目 / 组织</TableHead><TableHead>扫描范围</TableHead><TableHead>主机</TableHead>
                <TableHead>服务</TableHead><TableHead>发现</TableHead><TableHead>操作</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {query.data.projects.map(project => (
                <TableRow key={project.id}>
                  <TableCell>
                    <Link className="font-medium hover:underline" href={`/internal-pentest/projects/${project.id}/`}>{project.displayName}</Link>
                    <p className="text-xs text-muted-foreground">{project.organizationName}</p>
                  </TableCell>
                  <TableCell className="max-w-64 whitespace-normal break-words font-mono text-xs">{(project.targetInputs ?? project.cidrs).join(", ")}</TableCell>
                  <TableCell className="tabular-nums">{project.hostCount}</TableCell>
                  <TableCell className="tabular-nums">{project.serviceCount}</TableCell>
                  <TableCell className="tabular-nums">{project.findingCount}</TableCell>
                  <TableCell>
                    <Button variant="ghost" size="sm" onClick={() => setDialogId(project.id)}>查看资产</Button>
                  </TableCell>
                </TableRow>
              ))}
              {!query.data.projects.length && <TableRow><TableCell colSpan={6} className="py-10 text-center text-muted-foreground">暂无项目</TableCell></TableRow>}
            </TableBody>
          </Table>
          <TablePagination page={page} pageSize={size} total={query.data.totalSize} onPageChange={setPage} onPageSizeChange={value => { setSize(value); setPage(1) }} />
        </div>
      )}
      {(dialogId === "create" || selected) && <IntranetProjectDialog key={dialogId} project={selected} onClose={() => setDialogId(null)} />}
    </div>
  )
}
