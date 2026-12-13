"use client"

import * as React from "react"
import { useLocale, useTranslations } from "next-intl"
import { IconList, semanticIcons } from "@/components/icons"
import { useAuth } from "@/hooks/use-auth"
import { Button } from "@/components/ui/button"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { useConversationTimeline } from "@/hooks/use-conversation-timeline"
import { Skeleton } from "@/components/ui/skeleton"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import { textRole } from "@/lib/typography"
import { TimelinePanels, type TimelinePanel } from "./conversation-exploration-panels"
import styles from "./conversation-timeline-map.module.css"
import type { ConversationExploreRun, TimelineText } from "@/types/conversation-exploration.types"
import { TimelineMap } from "./conversation-timeline-map"
import { ConversationTimelineList } from "./conversation-timeline-list"
import { TimelineDetails, type TraceDetail, type TraceSelection } from "./conversation-timeline-steps"

const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i
function restoredPosition(key: string): { run: string; beforeRun: string; from: number; anchor?: string } {
  const initial = { run: "", beforeRun: "", from: 1 }
  try {
    const value = JSON.parse(sessionStorage.getItem(key) ?? "null")
    if (value && typeof value.run === "string" && uuid.test(value.run) && Number.isSafeInteger(value.from) && value.from > 0) {
      const anchor = typeof value.anchor === "string" && /^[1-9]\d{0,18}$/.test(value.anchor) ? value.anchor : undefined
      return { run: value.run, beforeRun: typeof value.beforeRun === "string" && uuid.test(value.beforeRun) ? value.beforeRun : "", from: value.from, anchor }
    }
  } catch { /* Storage is optional in private browsers. */ }
  return initial
}

export function ConversationExploration({ conversationId, running }: { conversationId: string; running: boolean }) {
  const user = useAuth().data?.user?.id
  return user ? <ConversationTimelineBody key={`${user}:${conversationId}`} user={user} conversationId={conversationId} running={running} /> : null
}

function ConversationTimelineBody({ conversationId, user, running }: { conversationId: string; user: number; running: boolean }) {
  const t = useTranslations("aiChat.exploration")
  const locale = useLocale()
  const positionKey = `skyshield:exploration:${user}:${conversationId}`
  const [initial] = React.useState(() => restoredPosition(positionKey))
  const [run, setRun] = React.useState(initial.run)
  const [beforeRun, setBeforeRun] = React.useState(initial.beforeRun)
  const [position, setPosition] = React.useState({ from: initial.from, anchor: initial.anchor })
  const [findingCursors, setFindingCursors] = React.useState([""])
  const [view, setView] = React.useState("timeline")
  const [focus, setFocus] = React.useState<{ run: string; receiptId: string; step?: number } | null>(null)
  const [selection, setSelection] = React.useState<{ run: string; item: TraceSelection } | null>(null)
  const [panel, setPanel] = React.useState<TimelinePanel | null>(null)
  const [returnPanel, setReturnPanel] = React.useState<TimelinePanel | null>(null)
  const afterFinding = findingCursors[findingCursors.length - 1]
  const query = useConversationTimeline(user, conversationId, run, beforeRun, position.from, afterFinding, running, position.anchor)
  const graph = query.data
  const active = graph?.run
  const activeId = active?.id
  const from = !query.isPlaceholderData && graph?.from ? graph.from : position.from
  const firstActivity = graph?.steps?.[0]?.activityId
  React.useEffect(() => {
    try {
      if (!run) sessionStorage.removeItem(positionKey)
      else if (activeId === run && !query.isPlaceholderData) {
        sessionStorage.setItem(positionKey, JSON.stringify({ run, beforeRun, from, anchor: firstActivity }))
      }
    } catch { /* The current in-memory selection remains usable. */ }
  }, [positionKey, run, beforeRun, from, firstActivity, activeId, query.isPlaceholderData])
  const select = (item: TraceSelection) => {
    if (!active) return
    if (item.kind === "finding") setFocus({ run: active.id, receiptId: item.finding.receiptId, step: item.finding.step })
    setReturnPanel(panel)
    setPanel(null)
    setSelection({ run: active.id, item })
  }
  const selectRun = (id: string, cursor = beforeRun) => {
    setRun(id); setBeforeRun(cursor); setPosition({ from: 1, anchor: undefined }); setFindingCursors([""]); setSelection(null); setPanel(null); setReturnPanel(null)
    setFocus(null)
  }
  const go = React.useCallback((step: number, revealSteps = true) => {
    if (!activeId) return
    setRun(activeId); setPosition({ from: step, anchor: undefined }); setSelection(null)
    setFocus(current => current?.step === step ? current : null)
    if (revealSteps) setPanel("steps")
  }, [activeId])
  const record = (title: string, item?: TimelineText) => select({ kind: "record", title, text: item?.text || t("noSummary"), id: item?.activityId })
  const stateLabel = (state: string) => t.has(`states.${state}`) ? t(`states.${state}`) : state
  const runLabel = (entry: ConversationExploreRun) => `${new Date(entry.createdAt).toLocaleString(locale)} · ${stateLabel(entry.status)}`
  const reason = active?.terminalReason && active.terminalReason !== active.status
    ? (t.has(`terminalReasons.${active.terminalReason}`) ? t(`terminalReasons.${active.terminalReason}`) : active.terminalReason)
    : undefined
  const openRequest = () => record(t("request"), graph?.request)
  const openOutcome = () => select({ kind: "outcome" })
  const selectFindingPage = (forward: boolean) => {
    if (!active) return
    setRun(active.id); setSelection(null)
    setFindingCursors(value => forward && graph?.nextFinding ? [...value, graph.nextFinding] : value.length > 1 ? value.slice(0, -1) : value)
  }
  const choices = active && !graph?.runs.some(item => item.id === active.id) ? [active, ...(graph?.runs ?? [])] : graph?.runs ?? []
  const counts = graph?.counts
  // Keep an open drawer on the stable occurrence while its result arrives.
  const selectedItem = selection && selection.run === active?.id ? selection.item : null
  let detail: TraceDetail | null = null
  if (selectedItem?.kind === "outcome" && active && graph) {
    detail = {
      kind: "outcome", title: [stateLabel(active.status), reason].filter(Boolean).join(" · "),
      text: graph.conclusion.text || t(active.running ? "inProgress" : "noConclusion"),
      id: graph.conclusion.activityId, terminalRecord: graph.terminalRecord, lastProgress: graph.lastProgress,
    }
  } else if (selectedItem?.kind === "step") {
    const refreshed = graph?.steps.find(s => s.activityId === selectedItem.step.activityId)
    detail = { kind: "step", step: refreshed ?? selectedItem.step }
  } else if (selectedItem?.kind === "finding") {
    const refreshed = graph?.findings.find(f => f.receiptId === selectedItem.finding.receiptId)
      ?? graph?.mapFindings?.find(f => f.receiptId === selectedItem.finding.receiptId)
    detail = { kind: "finding", finding: refreshed ?? selectedItem.finding }
  } else if (selectedItem?.kind === "record") {
    detail = selectedItem
  }
  return <div className={styles.workspace}>
    <div className="flex flex-wrap items-center gap-2">
      <Select value={active?.id ?? ""} onValueChange={id => selectRun(id)} disabled={!choices.length}>
        <SelectTrigger size="sm" aria-label={t("selectRun")} className="w-full sm:w-auto"><SelectValue placeholder={t("selectRun")}>{active ? runLabel(active) : undefined}</SelectValue></SelectTrigger>
        <SelectContent>{choices.map(entry => <SelectItem key={entry.id} value={entry.id}>{runLabel(entry)}</SelectItem>)}</SelectContent>
      </Select>
      <Button variant="ghost" size="sm" onClick={() => { if (!run && !beforeRun && from === 1) void query.refetch(); selectRun("", "") }}>{t("latestRun")}</Button>
      {graph?.runsBefore && <Button variant="ghost" size="sm" onClick={() => selectRun("", graph.runsBefore)}>{t("olderRuns")}</Button>}
      <Button size="icon-sm" variant="ghost" aria-label={t("refresh")} onClick={() => void query.refetch()} disabled={query.isFetching}><semanticIcons.action.refresh className="size-4" /></Button>
      {active && <div className="ms-auto flex flex-wrap items-center gap-2">
        <Button size="sm" variant="outline" onClick={() => setPanel("steps")}><IconList className="size-3.5" />{t("steps")}</Button>
        <Button size="sm" variant="outline" onClick={() => setPanel("checks")}>{t("panels.checks")}</Button>
        <Button size="sm" variant="outline" onClick={() => setPanel("findings")}><semanticIcons.concept.vulnerability className="size-3.5" />{t("evidenceBranch")}{graph?.findingCount ? ` · ${graph.findingCount}` : ""}</Button>
      </div>}
    </div>
    {query.isError ? <div role="alert" className="p-4">{t("loadError")} <Button size="sm" variant="link" onClick={() => void query.refetch()}>{t("refresh")}</Button></div>
      : !graph ? <Skeleton className="min-h-64 flex-1" /> : !active || !counts ? <p className={textRole.bodySubtle}>{t("empty")}</p> : <>
        {graph.positionAdjusted && <p role="status" className={textRole.bodySubtle}>{t("positionAdjusted")}</p>}
        <Tabs value={view} onValueChange={value => setView(String(value))} className="min-h-0 flex-1">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <TabsList variant="filter" aria-label={t("view")}>
              <TabsTrigger value="timeline"><IconList className="size-4" />{t("timeline")}</TabsTrigger>
              <TabsTrigger value="map"><semanticIcons.concept.agentTopology className="size-4" />{t("graph")}</TabsTrigger>
            </TabsList>
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1" aria-label={t("wholeRun")}>
              <span className={textRole.compactPrimary}>{t("map.sections", { count: graph.sections.length })} · {t("stepCount", { count: counts.steps })} · {t("registrations", { count: graph.findingCount })}</span>
              {(["failed", "pending", "interrupted", "missing"] as const).map(label => counts[label] > 0 && <span key={label} className={textRole.compactCaption}>{t(`totals.${label}`)} {counts[label]}</span>)}
            </div>
          </div>
          <TabsContent value="timeline" className="flex min-h-0 flex-col">
            <ConversationTimelineList key={active.id} graph={graph} from={from} choose={go} goal={openRequest} outcome={openOutcome} status={stateLabel(active.status)} reason={reason} />
          </TabsContent>
          <TabsContent value="map" className="flex min-h-0 flex-col gap-2">
            <TimelineMap key={active.id} graph={graph} from={from} choose={go} goal={openRequest} outcome={openOutcome}
              focusedReceiptId={focus?.run === active.id ? focus.receiptId : undefined}
              receipts={finding => select({ kind: "finding", finding })} />
            <p className={textRole.compactCaption}>{t("map.sequenceHint")}{reason && <> · {reason}</>}</p>
          </TabsContent>
        </Tabs>
        {panel && <TimelinePanels panel={panel} change={setPanel} close={() => setPanel(null)} graph={graph} from={from} busy={query.isPlaceholderData} go={go} select={select} record={record} selectFindingPage={selectFindingPage} findingCursors={findingCursors} />}
      </>}
    {detail && active && <TimelineDetails key={active.id + ":" + (detail.kind === "step" ? detail.step.activityId : detail.kind === "finding" ? detail.finding.receiptId : detail.kind)}
      selected={detail} user={user} conversation={conversationId} run={active.id}
      close={() => { setSelection(null); setPanel(returnPanel); setReturnPanel(null) }} go={go} />}
  </div>
}
