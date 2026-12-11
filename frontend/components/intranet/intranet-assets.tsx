"use client"

import { useMemo, useState } from "react"
import Link from "next/link"
import { ListTree, Network, RefreshCw } from "lucide-react"
import { useLocale, useTranslations } from "next-intl"
import { Button } from "@/components/ui/button"
import { Skeleton } from "@/components/ui/skeleton"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { DetailDrawer, DETAIL_DRAWER_COMPACT_BODY_CLASS } from "@/components/shared/detail-drawer"
import { AppErrorState } from "@/components/shared/feedback/app-error-state"
import { CoverageTopology } from "@/components/shared/asset-coverage/coverage-topology"
import { CoverageTree } from "@/components/shared/asset-coverage/coverage-tree"
import { buildCoverageTree, type CoverageTreeIndex } from "@/components/shared/asset-coverage/coverage-tree-model"
import { coverageVisuals } from "@/components/shared/asset-coverage/coverage-visuals"
import { useIntranetGraph } from "@/hooks/use-intranet"
import { normalizeError } from "@/lib/errors/normalize-error"
import type { CoverageKind, CoverageNode } from "@/types/asset-coverage.types"
import type { IntranetGraph } from "@/types/intranet.types"
import { intranetAssetText, intranetServiceRows, toIntranetCoverage } from "./intranet-asset-model"

type AssetList = "hosts" | "services"

export function IntranetAssets({ id, onShowList }: { id: string; onShowList?: (list: AssetList) => void }) {
  const query = useIntranetGraph(id, "topology")
  if (query.error) return <AppErrorState error={normalizeError(query.error)} onRetry={query.refetch} />
  if (!query.data) return <Skeleton className="h-[68vh] min-h-96 w-full" />
  return <IntranetAssetViews key={id} id={id} graph={query.data} refreshing={query.isFetching} onRefresh={() => void query.refetch()} onShowList={onShowList} />
}

function IntranetAssetViews({ id, graph, refreshing, onRefresh, onShowList }: {
  id: string
  graph: IntranetGraph
  refreshing: boolean
  onRefresh: () => void
  onShowList?: (list: AssetList) => void
}) {
  const t = useTranslations("intranet.assets")
  const coverage = useTranslations("aiTasks.coverageGraph")
  const locale = useLocale()
  const [mode, setMode] = useState<"graph" | "tree">("graph")
  const [selectedKey, setSelectedKey] = useState<string | null>(null)
  const [detailOpen, setDetailOpen] = useState(false)
  const { nodes, edges, truncated } = graph
  const data = useMemo(() => toIntranetCoverage(nodes, edges, truncated), [nodes, edges, truncated])
  const index = useMemo(() => buildCoverageTree(data), [data])
  const detailsByKey = useMemo(() => new Map(nodes.map(node => [node.id, node.details])), [nodes])
  const selected = selectedKey ? index.nodes.get(selectedKey) : undefined
  const treeSelection = selected ?? index.roots[0]
  const counts = useMemo(() => ({
    hosts: data.nodes.filter(node => node.kind === "host").length,
    services: data.nodes.filter(node => node.kind === "service").length,
  }), [data.nodes])

  function showTree() {
    setMode("tree")
    setDetailOpen(false)
  }

  return (
    <div className="space-y-3" data-workspace-width={mode === "graph" ? "full" : undefined}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-0.5 rounded-lg bg-muted p-1" role="group" aria-label={coverage("viewMode")}>
          <Button size="sm" variant={mode === "graph" ? "surface" : "ghost"} aria-pressed={mode === "graph"} onClick={() => setMode("graph")}>
            <Network aria-hidden="true" />{coverage("title")}
          </Button>
          <Button size="sm" variant={mode === "tree" ? "surface" : "ghost"} aria-pressed={mode === "tree"} onClick={showTree}>
            <ListTree aria-hidden="true" />{coverage("treeView")}
          </Button>
        </div>
        <div className="flex items-center gap-2">
          <span className="text-xs tabular-nums text-muted-foreground">{t("counts", counts)}</span>
          <Button size="icon-sm" variant="outline" aria-label={coverage("refresh")} title={coverage("refresh")} disabled={refreshing} onClick={onRefresh}>
            <RefreshCw aria-hidden="true" />
          </Button>
        </div>
      </div>
      <p className="text-xs text-muted-foreground" role="status">
        {graph.inventorySource
          ? t("snapshot", { time: new Date(graph.inventorySource.finishedAt).toLocaleString(locale) })
          : t("awaitingSnapshot")}
      </p>
      {data.truncated && (
        <div role="status" className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
          <span>{t("truncated")}</span>
          {(["hosts", "services"] as const).map(list => onShowList ? (
            <Button key={list} size="content" variant="link" className="h-auto p-0 text-xs" onClick={() => onShowList(list)}>{t(list)}</Button>
          ) : (
            <Link key={list} href={`/internal-pentest/projects/${id}/?tab=${list}`} className="text-primary underline-offset-4 hover:underline">{t(list)}</Link>
          ))}
        </div>
      )}
      {!data.nodes.length && <p className="rounded-lg border border-dashed p-8 text-center text-sm text-muted-foreground">{t("empty")}</p>}
      {treeSelection && (
        <div hidden={mode !== "tree"} data-slot="coverage-tree-layout" className="overflow-hidden rounded-xl border bg-card">
          <div className="flex min-h-[30rem] flex-col lg:h-[68vh] lg:flex-row">
            <CoverageTree intranet index={index} selectedKey={treeSelection.key} coverageEnabled onSelect={node => setSelectedKey(node.key)} />
            <aside className="max-h-[40vh] min-h-40 overflow-y-auto border-t bg-muted/20 lg:max-h-none lg:w-80 lg:shrink-0 lg:border-l lg:border-t-0" aria-label={coverage("treeDetail")}>
              <div className="flex items-start gap-3 border-b p-4">
                <AssetIcon kind={treeSelection.kind} />
                <div className="min-w-0 space-y-1">
                  <AssetType node={treeSelection} />
                  <h2 className="break-words text-sm font-semibold">{treeSelection.label}</h2>
                </div>
              </div>
              <IntranetAssetDetails node={treeSelection} details={detailsByKey.get(treeSelection.key)} index={index} truncated={truncated} />
            </aside>
          </div>
        </div>
      )}
      {mode === "graph" && data.nodes.length > 0 && (
        <CoverageTopology intranet graph={data} onShowTree={showTree} onSelect={node => { setSelectedKey(node.key); setDetailOpen(true) }} />
      )}
      <DetailDrawer
        open={mode === "graph" && detailOpen && Boolean(selected)}
        onOpenChange={setDetailOpen}
        title={selected?.label ?? coverage("treeDetail")}
        description={coverage("treeDetail")}
        headerMeta={selected && <AssetType node={selected} />}
      >
        {selected && <div className={DETAIL_DRAWER_COMPACT_BODY_CLASS}><IntranetAssetDetails node={selected} details={detailsByKey.get(selected.key)} index={index} truncated={truncated} /></div>}
      </DetailDrawer>
    </div>
  )
}

function AssetIcon({ kind }: { kind: CoverageKind }) {
  const { icon: Icon, color } = coverageVisuals[kind]
  return <span className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-background" style={{ color }}><Icon className="size-4" aria-hidden="true" /></span>
}

function AssetType({ node }: { node: CoverageNode }) {
  const t = useTranslations("aiTasks.coverageGraph")
  return (
    <div className="flex items-center gap-2 text-xs text-muted-foreground">
      <span>{t(`kinds.${node.kind}`)}</span>
      {node.tested && <span className="flex items-center gap-1.5 text-emerald-600 dark:text-emerald-400" title={t("intranetTestedHelp")}>
        <span className="size-1.5 rounded-full bg-current" aria-hidden="true" />{t("topologyTested")}
      </span>}
    </div>
  )
}

function IntranetAssetDetails({ node, details, index, truncated }: {
  node: CoverageNode
  details?: Record<string, unknown>
  index: CoverageTreeIndex
  truncated: boolean
}) {
  const t = useTranslations("intranet.assets")
  const coverage = useTranslations("aiTasks.coverageGraph")
  const locale = useLocale()
  const parent = index.nodes.get(index.primaryParent.get(node.key) ?? "")
  const groups = index.children.get(node.key)
  const hostServices = node.kind === "host" ? groups?.get("service") ?? [] : null
  const lastSeen = new Date(intranetAssetText(details, "lastSeenAt"))
  const fields = [
    ...(parent ? [[coverage(`kinds.${parent.kind}`), parent.label]] : []),
    ...(node.kind === "host" ? [[t("hostname"), node.hostname], [t("os"), intranetAssetText(details, "operatingSystem")]] : []),
    ...(node.kind === "service" ? [[t("version"), intranetAssetText(details, "version")], [t("fingerprint"), intranetAssetText(details, "banner")]] : []),
    [t("lastSeen"), Number.isFinite(lastSeen.getTime()) ? lastSeen.toLocaleString(locale) : ""],
    ...Array.from(groups ?? [])
      .filter(([kind]) => !(node.kind === "host" && kind === "service"))
      .map(([kind, children]) => [coverage(`kinds.${kind}`), children.length.toLocaleString(locale)]),
  ].filter(([, value]) => Boolean(value))

  return (
    <>
      {fields.length > 0 && <dl className="grid grid-cols-[5rem_minmax(0,1fr)] items-start gap-x-3 gap-y-3 p-4 text-sm">
        {fields.map(([label, value]) => (
          <div key={label} className="contents">
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="min-w-0 whitespace-pre-wrap break-words">{value}</dd>
          </div>
        ))}
      </dl>}
      {hostServices && <HostServiceList services={hostServices} truncated={truncated} />}
    </>
  )
}

function HostServiceList({ services, truncated }: { services: readonly CoverageNode[]; truncated: boolean }) {
  const t = useTranslations("intranet.assets")
  const rows = intranetServiceRows(services)
  const heading = t(truncated ? "loadedHostServices" : "hostServices", { count: rows.length })

  return (
    <section className="space-y-2 border-t p-4" aria-label={heading}>
      <h3 className="text-sm font-medium">{heading}</h3>
      {rows.length === 0 ? <p className="text-xs text-muted-foreground">{t("noLoadedServices")}</p> : (
        <div className="overflow-hidden rounded-md border bg-card">
          <Table>
            <TableHeader>
              <TableRow><TableHead>{t("port")}</TableHead><TableHead>{t("serviceType")}</TableHead></TableRow>
            </TableHeader>
            <TableBody>
              {rows.map(row => (
                <TableRow key={row.key}>
                  <TableCell className="font-mono tabular-nums">{row.port ?? "—"}{row.protocol && `/${row.protocol}`}</TableCell>
                  <TableCell className="whitespace-normal break-all">{row.name || <span className="text-muted-foreground">{t("unidentifiedService")}</span>}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
    </section>
  )
}
