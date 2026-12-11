"use client"

import { useState } from "react"
import { useRouter } from "next/navigation"
import Link from "next/link"
import { ChevronLeft, Trash2 } from "lucide-react"
import { PageHeader } from "@/components/common/page-header"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Skeleton } from "@/components/ui/skeleton"
import { AppErrorState } from "@/components/shared/feedback/app-error-state"
import { useIntranetCapabilities, useIntranetMutations, useIntranetProject } from "@/hooks/use-intranet"
import { getErrorMessage } from "@/lib/api-client"
import { normalizeError } from "@/lib/errors/normalize-error"
import { newRequestId } from "@/lib/request-id"
import type { IntranetScanMode } from "@/types/intranet.types"
import { IntranetOverview } from "./intranet-overview"
import { IntranetFindings, IntranetHosts, IntranetReports, IntranetScans, IntranetServices } from "./intranet-records"
import { IntranetAssets } from "./intranet-assets"
import { formatProjectPorts } from "./intranet-project-ports"

const projectTabs = {
  overview: "概况",
  assets: "内网资产",
  hosts: "主机",
  services: "服务",
  scans: "扫描记录",
  findings: "安全发现",
  reports: "任务与报告",
} as const

type ProjectTab = keyof typeof projectTabs

function isProjectTab(value: unknown): value is ProjectTab {
  return typeof value === "string" && Object.hasOwn(projectTabs, value)
}

export function IntranetProject({ id, initialTab = "overview" }: { id: string; initialTab?: string }) {
  const query = useIntranetProject(id)
  const capabilities = useIntranetCapabilities()
  const { scan, remove, cancelScans } = useIntranetMutations()
  const router = useRouter()
  const [tab, setTab] = useState<ProjectTab>(isProjectTab(initialTab) ? initialTab : "overview")
  const [mode, setMode] = useState<IntranetScanMode | "smb_inventory" | "netexec_inventory">("discovery")
  const [inventoryTargets, setInventoryTargets] = useState("")
  const [inventoryPort, setInventoryPort] = useState("445")
  const [error, setError] = useState("")
  const [deleting, setDeleting] = useState(false)
  const [confirmation, setConfirmation] = useState("")
  if (query.error) return <AppErrorState error={normalizeError(query.error)} onRetry={query.refetch} />
  const p = query.data
  if (!p) return <Skeleton className="h-80 w-full" />
  const activeScans = p.activeScanCount ?? 0

  async function stopScans() {
    setError("")
    try {
      await cancelScans.mutateAsync(id)
      setTab("scans")
    } catch (reason) {
      setError(getErrorMessage(reason))
    }
  }

  async function startScan() {
    setError("")
    try {
      const targets = inventoryTargets.split(/[\s,，]+/).filter(Boolean)
      const port = Number(inventoryPort)
      if ((mode === "smb_inventory" || mode === "netexec_inventory") && (!targets.length || !Number.isInteger(port) || port < 1 || port > 65535)) throw new Error("请填写目标 IP 或网段及有效的 SMB 端口")
      await scan.mutateAsync({ id, input: mode === "smb_inventory" ? { mode: "assessment", targets, ports: [port], options: { inventoryTool: "impacket" }, requestId: newRequestId() } : mode === "netexec_inventory" ? { mode: "assessment", targets, ports: Array.from(new Set([port, 88, 135, 389, 636, 3268, 9389])), options: { inventoryTool: "netexec", inventoryPort: port }, requestId: newRequestId() } : { mode, requestId: newRequestId() } })
      setTab("scans")
    } catch (reason) {
      setError(getErrorMessage(reason))
    }
  }

  async function deleteProject() {
    setError("")
    try {
      await remove.mutateAsync(id)
      router.push("/internal-pentest/projects/")
    } catch (reason) {
      setDeleting(false)
      setError(getErrorMessage(reason))
    }
  }

  return (
    <div className="space-y-3">
      <PageHeader
        code=""
        className="break-words px-0"
        title={p.displayName}
        description={p.organizationName}
        descriptionAction={(
          <div className="flex flex-wrap items-center gap-1.5">
            <Button size="sm" variant="ghost" render={<Link href="/internal-pentest/projects/" />}><ChevronLeft />项目列表</Button>
            <Button size="sm" render={<Link href={`/ai/chat/?agent=internal_pentest&projectId=${id}`} />}>AI 分析</Button>
            <Button size="icon-sm" variant="ghost" title="删除项目" aria-label="删除项目" onClick={() => { setError(""); setConfirmation(""); setDeleting(true) }}><Trash2 /></Button>
          </div>
        )}
      />
      <div className="flex flex-wrap items-center gap-2">
        <Select value={mode} onValueChange={value => { if (value === "discovery" || value === "assessment" || value === "smb_inventory" || value === "netexec_inventory") setMode(value) }}>
          <SelectTrigger aria-label="测绘方式" size="sm" className="w-44"><SelectValue>{mode === "discovery" ? "信息收集" : mode === "assessment" ? "服务安全检查" : mode === "smb_inventory" ? "SMB 签名盘点" : "NetExec SMB 盘点"}</SelectValue></SelectTrigger>
          <SelectContent>
            <SelectItem value="discovery">信息收集</SelectItem>
            <SelectItem value="assessment">服务安全检查</SelectItem>
            <SelectItem value="smb_inventory">SMB 签名盘点</SelectItem>
            <SelectItem value="netexec_inventory">NetExec SMB 盘点</SelectItem>
          </SelectContent>
        </Select>
        {(mode === "smb_inventory" || mode === "netexec_inventory") && <><Input aria-label="SMB 盘点目标" placeholder={mode === "smb_inventory" ? "IP 或网段，最多 32 个地址" : "IPv4，最多 8 个地址"} className="w-64" value={inventoryTargets} onChange={event => setInventoryTargets(event.target.value)} /><Input aria-label="SMB 端口" className="w-24" value={inventoryPort} onChange={event => setInventoryPort(event.target.value)} /></>}
        <Button size="sm" variant="outline" loading={scan.isPending} loadingLabel="正在提交…" disabled={activeScans > 0 || (mode === "smb_inventory" ? !capabilities.data?.impacket?.ready : mode === "netexec_inventory" ? !capabilities.data?.netexec?.ready : !capabilities.data?.fscan.ready)} onClick={startScan}>开始测绘</Button>
        <Button size="sm" variant="outline" loading={cancelScans.isPending} loadingLabel="正在请求停止…" disabled={activeScans === 0 || p.canEditScope === false} onClick={stopScans}>停止测绘</Button>
        {capabilities.isPending ? <span className="text-xs text-muted-foreground">检查工具中…</span>
          : mode === "smb_inventory" ? !capabilities.data?.impacket?.ready && <span className="text-xs text-muted-foreground">{capabilities.data?.impacket?.message || "Impacket 不可用"}</span> : mode === "netexec_inventory" ? !capabilities.data?.netexec?.ready && <span className="text-xs text-muted-foreground">{capabilities.data?.netexec?.message || "NetExec 不可用"}</span> : !capabilities.data?.fscan.ready && <span className="text-xs text-muted-foreground">{capabilities.data?.fscan.message || "扫描工具不可用"}</span>}
        {capabilities.error && <Button variant="link" size="sm" onClick={() => void capabilities.refetch()}>重试</Button>}
      </div>
      {activeScans > 0 && <p role="status" className="text-xs text-muted-foreground">本项目有 {activeScans} 个扫描尚未结束。停止测绘会取消排队任务，并通知正在执行的扫描退出；可在扫描记录中查看状态。</p>}
      {mode === "netexec_inventory" && <p className="text-xs text-muted-foreground">NetExec 还会访问 88、135、389、636、3268、9389 端口，并尝试匿名及 Guest 登录；这些端口须在项目范围内。</p>}
      {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
      <Tabs value={tab} onValueChange={value => { if (isProjectTab(value)) setTab(value) }}>
        <div className="max-w-full overflow-x-auto">
          <TabsList variant="content" className="w-max">
            {Object.entries(projectTabs).map(([key, label]) => <TabsTrigger key={key} value={key}>{label}</TabsTrigger>)}
          </TabsList>
        </div>
        <TabsContent value="overview">
          {tab === "overview" && <div className="space-y-3">
            <IntranetOverview projectId={id} />
            <details className="rounded-lg border px-3 py-2.5 text-sm">
              <summary className="cursor-pointer font-medium">扫描范围</summary>
              <dl className="mt-3 grid grid-cols-[5rem_minmax(0,1fr)] gap-2">
                <dt className="text-muted-foreground">目标</dt><dd className="whitespace-pre-wrap break-words font-mono text-xs">{(p.targetInputs ?? p.cidrs).join("\n")}</dd>
                <dt className="text-muted-foreground">信息收集端口</dt><dd className="break-words font-mono text-xs">{formatProjectPorts(p.ports)}</dd>
                {p.description && <><dt className="text-muted-foreground">备注</dt><dd className="whitespace-pre-wrap break-words">{p.description}</dd></>}
              </dl>
            </details>
          </div>}
        </TabsContent>
        <TabsContent value="assets">{tab === "assets" && <IntranetAssets id={id} onShowList={setTab} />}</TabsContent>
        <TabsContent value="hosts">{tab === "hosts" && <IntranetHosts id={id} />}</TabsContent>
        <TabsContent value="services">{tab === "services" && <IntranetServices id={id} />}</TabsContent>
        <TabsContent value="scans">{tab === "scans" && <IntranetScans id={id} />}</TabsContent>
        <TabsContent value="findings">{tab === "findings" && <IntranetFindings id={id} />}</TabsContent>
        <TabsContent value="reports">{tab === "reports" && <IntranetReports id={id} />}</TabsContent>
      </Tabs>
      <Dialog open={deleting} onOpenChange={value => { if (!remove.isPending) setDeleting(value) }}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>删除内网项目</DialogTitle>
            <DialogDescription>先停止项目任务。已归集的资产、漏洞及历史证据会保留。</DialogDescription>
          </DialogHeader>
          {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
          {activeScans > 0 && <div className="space-y-2"><p role="status" className="text-sm text-muted-foreground">还有 {activeScans} 个扫描尚未结束。停止完成后即可删除项目。</p><Button variant="outline" disabled={p.canEditScope === false} loading={cancelScans.isPending} loadingLabel="正在请求停止…" onClick={stopScans}>停止项目测绘</Button></div>}
          <label className="space-y-2 text-sm">输入「{p.displayName}」确认<Input value={confirmation} onChange={event => setConfirmation(event.target.value)} aria-label="确认删除的内网项目名称" /></label>
          <Button variant="destructive" loading={remove.isPending} loadingLabel="正在删除…" disabled={activeScans > 0 || confirmation !== p.displayName} onClick={deleteProject}>确认删除</Button>
        </DialogContent>
      </Dialog>
    </div>
  )
}
