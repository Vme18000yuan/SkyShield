"use client"
import { useState } from "react"
import Link from "next/link"
import { Button } from "@/components/ui/button"
import { Skeleton } from "@/components/ui/skeleton"
import { useIntranetProjects } from "@/hooks/use-intranet"
import { IntranetProjectSelect } from "./intranet-selectors"
import { IntranetAssets } from "./intranet-assets"
export function IntranetGraphPage({ initialProjectId }: { initialProjectId: string }) {
  const [selection, setSelection] = useState(initialProjectId)
  const projects = useIntranetProjects()
  const onlyProject = projects.data?.totalSize === 1 ? projects.data.projects[0]?.id : undefined
  const id = selection || onlyProject || ""

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        <IntranetProjectSelect value={id} onChange={setSelection} />
        {id && <Button variant="outline" size="sm" render={<Link href={`/internal-pentest/projects/${id}/`} />}>打开项目</Button>}
      </div>
      {id && <IntranetAssets id={id} />}
      {!id && projects.isPending && <Skeleton className="h-64 w-full" />}
    </div>
  )
}
