"use client"

import { useEffect, useRef } from "react"
import { useTranslations } from "next-intl"
import { ChevronRight, semanticIcons } from "@/components/icons"
import { Button } from "@/components/ui/button"
import { textRole } from "@/lib/typography"
import { cn } from "@/lib/utils"
import type { ConversationTimeline, TimelineSection } from "@/types/conversation-exploration.types"
import { timelineTaskTitle } from "./conversation-timeline-labels"

type TimelineListProps = {
  graph: ConversationTimeline
  from: number
  choose: (step: number) => void
  goal: () => void
  outcome: () => void
  status: string
  reason?: string
}

function SectionStatus({ section }: { section: TimelineSection }) {
  const t = useTranslations("aiChat.exploration")
  const incomplete = (["failed", "interrupted", "pending", "missing"] as const).filter(key => section[key] > 0)
  return <>
    {incomplete.map(key => <span key={key} className={cn(textRole.compactPrimary, key === "pending" ? "text-primary" : "text-destructive")}>
      {t(`totals.${key}`)} {section[key]}
    </span>)}
    {!incomplete.length && section.returned === section.steps && <span className={textRole.bodySubtle}>{t("states.succeeded")}</span>}
    {section.findings > 0 && <span className={textRole.compactPrimary}>{t("registrations", { count: section.findings })}</span>}
  </>
}

export function ConversationTimelineList({ graph, from, choose, goal, outcome, status, reason }: TimelineListProps) {
  const t = useTranslations("aiChat.exploration")
  const active = useRef<HTMLLIElement>(null)
  // Restore the reader's location, but never force-scroll on polling.
  useEffect(() => {
    if (from > 1) active.current?.scrollIntoView?.({ block: "nearest" })
  }, [from])
  return <section className="min-h-0 flex-1 overflow-y-auto rounded-lg border bg-muted/30" aria-label={t("mainline")}>
    <div className="mx-auto max-w-5xl p-3 sm:p-5">
      <Button variant="outline" size="action-card" onClick={goal} aria-haspopup="dialog">
        <semanticIcons.concept.target className="size-4 text-primary" />
        <span className="min-w-0 flex-1 space-y-1">
          <span className={cn(textRole.compactPrimary, "block")}>{t("request")}</span>
          <span className={cn(textRole.body, "line-clamp-2 break-words")}>{graph.request.text || t("noSummary")}</span>
        </span>
        <ChevronRight className="size-4 text-muted-foreground" />
      </Button>
      <ol className="relative space-y-2 py-3 before:absolute before:inset-y-0 before:left-4 before:border-l before:border-border">
        {graph.sections.map((section, index) => {
          const current = section.first <= from && from <= section.last
          return <li key={section.first} ref={current ? active : undefined} className="relative flex items-start gap-2 sm:gap-4">
            <span className={cn(textRole.compactPrimary, "mt-3 flex size-8 shrink-0 items-center justify-center rounded-full border bg-background tabular-nums",
              current && "border-interaction-accent bg-interaction-accent text-interaction-accent-foreground")}>{String(index + 1).padStart(2, "0")}</span>
            <Button size="action-card" variant="outline" aria-current={current ? "step" : undefined} aria-haspopup="dialog"
              className={cn("min-w-0 flex-1", current && "border-interaction-accent/50")} onClick={() => choose(section.first)}>
              <span className="min-w-0 flex-1 space-y-1.5">
                <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
                  <span className={cn(textRole.bodyStrong, "min-w-0 break-words")}>{timelineTaskTitle(t, section.purpose)}</span>
                  <span className={cn(textRole.badgeSubtle, "rounded bg-muted px-1.5 py-0.5")}>
                    {t(`taskPurpose.sources.${section.purpose?.source ?? "unknown"}`)}
                  </span>
                </span>
                <span className={cn(textRole.bodySubtle, "flex flex-wrap items-center gap-x-3 gap-y-1")}>
                  <span className="tabular-nums">{section.first === section.last ? t("stepNumber", { number: section.first }) : t("range", { first: section.first, last: section.last })}</span>
                  {section.purpose?.subject && <span className="break-all">{section.purpose.subject}</span>}
                  <SectionStatus section={section} />
                </span>
              </span>
              <ChevronRight className="size-4 text-muted-foreground" />
            </Button>
          </li>
        })}
        {!graph.sections.length && <li className={cn(textRole.bodySubtle, "py-2 pl-10")}>{t("noSteps")}</li>}
      </ol>
      <Button size="action-card" variant="outline" aria-haspopup="dialog" onClick={outcome}>
        <semanticIcons.concept.workflow className="size-4 text-primary" />
        <span className="min-w-0 flex-1 space-y-1">
          <span className={textRole.compactPrimary}>{[t("runOutcome"), status, reason].filter(Boolean).join(" · ")}</span>
          <span className={cn(textRole.body, "line-clamp-3 break-words")}>
            {graph.conclusion.text || t(graph.run?.running ? "inProgress" : "noConclusion")}
          </span>
        </span>
        <ChevronRight className="size-4 text-muted-foreground" />
      </Button>
    </div>
  </section>
}
