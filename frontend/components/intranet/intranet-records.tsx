"use client"

import { useState, type ReactNode } from "react"
import Link from "next/link"
import { Button } from "@/components/ui/button"
import { Badge } from "@/components/ui/badge"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Skeleton } from "@/components/ui/skeleton"
import { Markdown } from "@/components/settings/ai/artex-markdown"
import { TablePagination } from "@/components/ai/artex/table-pagination"
import { AppErrorState } from "@/components/shared/feedback/app-error-state"
import { useIntranetCollection, useIntranetMutations, useIntranetRuns, useIntranetScan } from "@/hooks/use-intranet"
import { normalizeError } from "@/lib/errors/normalize-error"
import { getErrorMessage } from "@/lib/api-client"
import type { IntranetCollections, IntranetScan } from "@/types/intranet.types"
import { scanEvidenceMessage } from "./intranet-scan-status"

const statusText: Record<string, string> = { queued: "排队中", running: "执行中", cancelling: "正在取消", cancelled: "已取消", succeeded: "已完成", partial: "部分完成", failed: "失败" }
const modeText = { discovery: "信息收集", assessment: "服务安全检查", bloodhound: "域分析（已停用）" }
const severityText: Record<string, string> = { critical: "严重", high: "高危", medium: "中危", low: "低危", info: "信息" }
const time = (value: string) => new Date(value).toLocaleString()
function ScanOptions({ scan }: { scan: IntranetScan }) {
  const options = scan.options
  if (!options || !Object.keys(options).length) return null
  return <div className="mt-2 space-y-1 text-xs"><div className="flex flex-wrap gap-1">{options.inventoryTool && <Badge variant="outline">{options.inventoryTool === "impacket" ? "Impacket SMB 盘点" : "NetExec SMB 盘点"}</Badge>}{options.bruteForce && <Badge variant="outline">暴力破解</Badge>}{options.webPoc && <Badge variant="outline">Web PoC</Badge>}{options.redisExploit && <Badge variant="outline">Redis 文件写入</Badge>}</div>{options.services?.length ? <p className="text-muted-foreground">服务：{options.services.join("、")}</p> : null}{options.pocFilter && <p className="break-all text-muted-foreground">PoC：{options.pocFilter}</p>}{options.redisExploit && <p className="break-all text-muted-foreground">写入路径：{options.redisExploit.writePath}</p>}{options.reason && <p className="max-w-sm whitespace-pre-wrap text-muted-foreground">调用理由：{options.reason}</p>}</div>
}
function Records<K extends keyof IntranetCollections>({ id, kind, scanId = "", emptyMessage = "暂无记录", columns }: { id: string; kind: K; scanId?: string; emptyMessage?: string; columns: { title: string; render: (row: IntranetCollections[K]) => ReactNode }[] }) {
  const [page, setPage] = useState(1), [size, setSize] = useState(20)
  const query = useIntranetCollection(id, kind, page, size, scanId)
  if (query.error) return <AppErrorState error={normalizeError(query.error)} onRetry={query.refetch} />
  if (!query.data) return <Skeleton className="h-56 w-full" />
  return <div className="overflow-hidden rounded-lg border"><Table><TableHeader><TableRow>{columns.map(c => <TableHead key={c.title}>{c.title}</TableHead>)}</TableRow></TableHeader><TableBody>{query.data.items.map(row => <TableRow key={row.id}>{columns.map(c => <TableCell key={c.title} className="max-w-xl whitespace-normal break-words">{c.render(row)}</TableCell>)}</TableRow>)}{!query.data.items.length && <TableRow><TableCell colSpan={columns.length} className="py-10 text-center text-muted-foreground">{emptyMessage}</TableCell></TableRow>}</TableBody></Table><TablePagination page={page} pageSize={size} total={query.data.totalSize} onPageChange={setPage} onPageSizeChange={n => { setSize(n); setPage(1) }} /></div>
}
export function IntranetHosts({ id }: { id: string }) { return <Records id={id} kind="hosts" columns={[{ title: "IP 地址", render: h => <span className="font-mono">{h.ip}</span> }, { title: "主机名", render: h => h.hostname || "—" }, { title: "操作系统", render: h => h.operatingSystem || "未识别" }, { title: "服务数量", render: h => h.serviceCount }, { title: "最近观测", render: h => time(h.lastSeenAt) }]} /> }
export function IntranetServices({ id }: { id: string }) { return <Records id={id} kind="services" columns={[{ title: "IP / 端口", render: s => <span className="font-mono">{s.ip}:{s.port}/{s.protocol}</span> }, { title: "服务", render: s => s.serviceName || "未识别" }, { title: "版本", render: s => s.version || "—" }, { title: "指纹", render: s => s.banner || "—" }, { title: "最近观测", render: s => time(s.lastSeenAt) }]} /> }
export function IntranetFindings({ id }: { id: string }) { return <Records id={id} kind="findings" columns={[{ title: "漏洞名称", render: f => <details><summary className="cursor-pointer font-medium">{f.displayName}</summary><div className="mt-3 space-y-2 text-sm"><p>{f.summary}</p><p className="text-muted-foreground">修复建议：{f.recommendation}</p><p className="break-all font-mono text-xs">观测证据：{f.observationId}</p></div></details> }, { title: "等级", render: f => <Badge variant="outline">{severityText[f.severity] ?? f.severity}</Badge> }, { title: "类型", render: f => f.vulnclass }, { title: "来源", render: f => f.source === "ai" ? "AI 分析" : "fscan" }, { title: "组织风险归集", render: f => f.vulnerabilityId ? `已归集 #${f.vulnerabilityId}` : "关联风险已删除" }, { title: "发现时间", render: f => time(f.createdAt) }]} /> }
export function IntranetScans({ id }: { id: string }) {
  const [selected, setSelected] = useState<IntranetScan | null>(null), [error, setError] = useState("")
  const { cancel } = useIntranetMutations()
  return <div className="space-y-3">{error && <p role="alert" className="text-sm text-destructive">{error}</p>}<Records id={id} kind="scans" columns={[
    { title: "任务", render: s => <div><p>{modeText[s.mode]}</p><p className="text-xs text-muted-foreground">{s.inputFilename || s.id.slice(0, 8)}</p><ScanOptions scan={s} /></div> },
    { title: "状态 / 进度", render: s => <div className="space-y-1"><Badge variant={s.status === "failed" ? "destructive" : "outline"}>{statusText[s.status]}</Badge><p className="text-xs text-muted-foreground">{s.phase}</p>{s.diagnostic && <p className="max-w-sm whitespace-pre-wrap text-xs text-destructive">{s.diagnostic}</p>}</div> },
    { title: "观测 / 发现", render: s => `${s.observationCount} / ${s.findingCount}` }, { title: "时间", render: s => <div className="space-y-1 text-xs"><p>创建：{time(s.createdAt)}</p>{s.startedAt && <p>开始：{time(s.startedAt)}</p>}{s.finishedAt && <p>结束：{time(s.finishedAt)}</p>}</div> },
    { title: "操作", render: s => <div className="flex flex-wrap gap-2"><Button variant="outline" size="sm" onClick={() => setSelected(s)}>查看证据</Button>{["queued", "running", "cancelling"].includes(s.status) && <Button variant="outline" size="sm" disabled={cancel.isPending} onClick={async () => { setError(""); try { await cancel.mutateAsync({ id, scan: s.id }) } catch (e) { setError(getErrorMessage(e)) } }}>{s.status === "queued" ? "取消排队" : s.status === "cancelling" ? "重试停止" : "停止"}</Button>}</div> },
  ]} /><Dialog open={Boolean(selected)} onOpenChange={open => { if (!open) setSelected(null) }}><DialogContent className="max-h-[90vh] overflow-auto sm:max-w-5xl"><DialogHeader><DialogTitle>扫描证据</DialogTitle><DialogDescription>已保存的扫描观测；任务状态会自动刷新。</DialogDescription></DialogHeader>{selected && <ScanEvidence key={selected.id} id={id} initial={selected} />}</DialogContent></Dialog></div>
}

function ScanEvidence({ id, initial }: { id: string; initial: IntranetScan }) {
  const query = useIntranetScan(id, initial.id)
  const scan = query.data ?? initial
  return <div className="space-y-3">
    <p role="status" className="text-sm">{statusText[scan.status]} · {scan.phase}</p>
    {scan.diagnostic && <p className="whitespace-pre-wrap text-sm text-destructive">{scan.diagnostic}</p>}
    {query.error && <p role="alert" className="text-sm text-destructive">任务状态刷新失败。<Button variant="link" size="sm" onClick={() => void query.refetch()}>重试</Button></p>}
    <Records id={id} scanId={scan.id} kind="observations" emptyMessage={scanEvidenceMessage(scan)} columns={[
      { title: "目标", render: o => `${o.ip}${o.port ? `:${o.port}` : ""}` },
      { title: "类型", render: o => o.kind }, { title: "状态", render: o => o.status },
      { title: "证据", render: o => <details><summary className="cursor-pointer text-primary">原始记录</summary><pre className="mt-2 max-w-xl whitespace-pre-wrap break-all text-xs">{JSON.stringify(o.details, null, 2)}</pre><p className="mt-2 font-mono text-xs">ID: {o.id}</p></details> },
    ]} />
  </div>
}
export function IntranetReports({ id }: { id: string }) {
  const query = useIntranetRuns(id)
  if (query.error) return <AppErrorState error={normalizeError(query.error)} onRetry={query.refetch} />
  if (!query.data) return <Skeleton className="h-56 w-full" />
  return <div className="space-y-3">{!query.data.runs.length && <p className="rounded-lg border border-dashed p-8 text-center text-sm text-muted-foreground">暂无 AI 任务</p>}{query.data.runs.map(run => <section key={run.id} className="space-y-3 rounded-lg border p-4"><div className="flex flex-wrap items-start justify-between gap-3"><div><h3 className="text-sm font-medium">{run.goal}</h3><p className="mt-1 text-xs text-muted-foreground">{time(run.createdAt)}</p></div><div className="flex gap-2"><Button size="sm" variant="outline" render={<Link href={`/ai/chat/?c=intranet:${run.taskId}`} />}>AI 对话</Button><Button size="sm" variant="outline" render={<Link href={`/internal-pentest/tasks/${run.taskId}/`} />}>AI 任务</Button>{run.report && <Button size="sm" variant="outline" onClick={() => { const url = URL.createObjectURL(new Blob([run.report], { type: "text/markdown;charset=utf-8" })); const link = document.createElement("a"); link.href = url; link.download = `intranet-${run.taskId}.md`; link.click(); setTimeout(() => URL.revokeObjectURL(url), 1000) }}>下载报告</Button>}</div></div>{run.report ? <details><summary className="cursor-pointer text-sm text-primary">查看评估报告</summary><div className="mt-4"><Markdown text={run.report} /></div></details> : <p className="text-sm text-muted-foreground">暂无报告</p>}</section>)}</div>
}
