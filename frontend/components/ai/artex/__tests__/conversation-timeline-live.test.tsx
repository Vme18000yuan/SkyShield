import { act, fireEvent, screen, within } from "@testing-library/react"
import { describe, expect, it, vi } from "vitest"
import { ConversationExploration } from "@/components/ai/conversation-exploration"
import { renderWithProviders } from "@/test/utils/render-with-providers"
import type { ConversationTimeline } from "@/types/conversation-exploration.types"

const { read, readDetail, get } = vi.hoisted(() => ({ read: vi.fn(), readDetail: vi.fn(), get: vi.fn() }))
vi.mock("@/lib/api-client", () => ({ api: { get } }))
vi.mock("@/hooks/use-auth", () => ({ useAuth: () => ({ data: { user: { id: 7 } } }) }))
vi.mock("@/services/conversation-exploration.service", () => ({ getConversationTimeline: read, getConversationExplorationDetail: readDetail }))
vi.mock("@/components/ai/conversation-timeline-map", () => ({ TimelineMap: () => null }))
vi.mock("next-intl", () => ({ useLocale: () => "en", useTranslations: () => Object.assign((key: string) => key, { has: () => true }) }))

describe("live step detail", () => {
  it("opens only the selected receipt and fetches other runs on explicit history selection", async () => {
    const run = { id: "first-run", status: "completed", createdAt: "2026-01-01T00:00:00Z", running: false }
    const finding = { receiptId: "11", vulnerabilityId: 42, title: "Registration A", severity: "low", reviewed: false }
    read.mockResolvedValue({
      run, runs: [run], request: { text: "Compare" }, conclusion: { text: "Done" },
      counts: { steps: 0 }, sections: [], steps: [], checks: [], findings: [finding], findingCount: 1,
    })
    get.mockResolvedValueOnce({ data: { items: [{ name: "first.txt", source: "artifact", text: "First note" }] } })
      .mockResolvedValueOnce({ data: { items: [
        { name: "first.txt", source: "artifact", text: "First note", receiptId: "11" },
        { name: "second.txt", source: "artifact", text: "Later note", receiptId: "12" },
      ] } })
    renderWithProviders(<ConversationExploration conversationId="chat" running={false} />)
    fireEvent.click(await screen.findByRole("button", { name: /evidenceBranch/ }))
    fireEvent.click(await screen.findByText("Registration A"))
    expect(await screen.findByText("first.txt")).toBeVisible()
    expect(get).toHaveBeenCalledTimes(1)
    expect(get).toHaveBeenCalledWith("/aiConversations/chat/runs/first-run/receipts/11/evidence")
    expect(screen.queryByText("second.txt")).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole("tab", { name: "historyEvidence" }))
    expect(await screen.findByText("second.txt")).toBeVisible()
    expect(get).toHaveBeenLastCalledWith("/aiVulnerabilityEvidence/42")
    expect(screen.getByText("historyScope")).toBeVisible()
  })

  it("keeps the outcome drawer current as a run finishes, without treating progress as the answer", async () => {
    const run = { id: "running", status: "running", createdAt: "2026-01-01T00:00:00Z", running: true }
    const fixture: ConversationTimeline = {
      run, runs: [run], request: { text: "Compare totals" }, conclusion: { text: "" },
      counts: { steps: 0, returned: 0, failed: 0, pending: 0, interrupted: 0, missing: 0, measured: 0, overlap: 0 },
      sections: [], steps: [], checks: [], checksTruncated: false, findings: [], findingCount: 0,
    }
    read.mockResolvedValue(fixture)
    const { queryClient } = renderWithProviders(<ConversationExploration conversationId="result" running />)
    fireEvent.click(await screen.findByRole("button", { name: /runOutcome/ }))
    const sheet = await screen.findByRole("dialog")
    expect(within(sheet).getByText("inProgress")).toBeVisible()
    const key = ["conversation-timeline", 7, "result", "", "", 1, ""]
    act(() => { queryClient.setQueryData(key, {
      ...fixture, run: { ...run, running: false, status: "interrupted", terminalReason: "user_stop" },
      lastProgress: { text: "I will compare totals", activityId: "9" },
    }) })
    expect(await within(sheet).findByText("noConclusion")).toBeVisible()
    expect(within(sheet).getByText("lastProgress")).toBeVisible()
    expect(within(sheet).getByText("I will compare totals")).toBeVisible()
    expect(within(sheet).getByText(/terminalReasons.user_stop/)).toBeVisible()
    expect(within(sheet).queryByText("inProgress")).not.toBeInTheDocument()
  })

  it("defaults to the ordered timeline and labels inferred titles even when an object is present", async () => {
    const run = { id: "ordered", status: "completed", createdAt: "2026-01-01T00:00:00Z", running: false }
    const counts = { steps: 1, returned: 1, failed: 0, pending: 0, interrupted: 0, missing: 0, measured: 1, overlap: 0 }
    read.mockResolvedValue({
      run, runs: [run], request: { text: "Compare" }, conclusion: { text: "Done" },
      counts: { ...counts, steps: 3, returned: 3 }, steps: [], checks: [], findings: [], findingCount: 0,
      sections: ["First", "Second", "Third"].map((text, i) => ({
        ...counts, tool: "Read", first: i + 1, last: i + 1, findings: 0,
        purpose: { source: "observed", subject: "records.csv", text },
      })),
    })
    renderWithProviders(<ConversationExploration conversationId="ordered" running={false} />)
    expect(await screen.findByRole("tab", { name: "timeline" })).toHaveAttribute("aria-selected", "true")
    const items = screen.getAllByRole("listitem")
    expect(items).toHaveLength(3)
    for (const [i, name] of ["First", "Second", "Third"].entries()) {
      expect(items[i]).toHaveTextContent(name)
      expect(items[i]).toHaveTextContent("taskPurpose.sources.observed")
      expect(items[i]).toHaveTextContent("records.csv")
    }
  })

  it("shows the purpose above the steps and opens its own source on demand", async () => {
    const run = { id: "r", status: "completed", createdAt: "2026-01-01T00:00:00Z", running: false }
    const counts = { steps: 1, returned: 1, failed: 0, pending: 0, interrupted: 0, missing: 0, measured: 0, overlap: 0 }
    const graph: ConversationTimeline = { run, runs: [run], request: { text: "Summary" }, conclusion: { text: "" }, counts,
      sections: [{ ...counts, first: 1, last: 1, tool: "Bash", findings: 0, purpose: { source: "statement", text: "Compare invoice totals", basis: [{ step: 0, activityId: "19" }] } }],
      steps: [], checks: [], checksTruncated: false, findings: [], findingCount: 0 }
    read.mockResolvedValue(graph)
    readDetail.mockResolvedValue("Current task: Compare invoice totals")
    renderWithProviders(<ConversationExploration conversationId="purpose" running={false} />)
    await screen.findByRole("button", { name: "steps" })
    expect(screen.queryByRole("heading", { name: "Compare invoice totals" })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole("button", { name: "steps" }))
    expect(await screen.findByRole("heading", { name: "Compare invoice totals" })).toBeVisible()
    expect(readDetail).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole("button", { name: "taskPurpose.basisRecord" }))
    const drawer = await screen.findByRole("dialog")
    const summary = within(drawer).getByText("#19").closest("summary")!
    fireEvent.click(summary)
    expect(await within(drawer).findByText("Current task: Compare invoice totals")).toBeVisible()
    expect(readDetail).toHaveBeenCalledWith("purpose", "19", expect.any(AbortSignal))
    fireEvent.click(within(drawer).getByRole("button", { name: "close" }))
    expect(await screen.findByRole("heading", { name: "Compare invoice totals" })).toBeVisible()
  })
  it("restores the pinned run and step for the current user and conversation", async () => {
    const id="10000000-0000-4000-9000-000000000033"
    const key="skyshield:exploration:7:pinned"
    sessionStorage.setItem(key,JSON.stringify({run:id,from:33,anchor:"250"}))
    try {
      read.mockResolvedValue({run:null,runs:[],sections:[]})
      const view=renderWithProviders(<ConversationExploration conversationId="pinned" running={false} />)
      await screen.findByText("empty")
      expect(read).toHaveBeenCalledWith("pinned",id,"",33,"",expect.any(AbortSignal),"250")
      view.unmount()
    } finally { sessionStorage.removeItem(key) }
  })
  it("attaches a delayed result to the same open drawer", async () => {
    const run = { id: "run", status: "running", createdAt: "2026-01-01T00:00:00Z", running: true }
    const counts = { steps: 1, returned: 0, failed: 0, pending: 1, interrupted: 0, missing: 0, measured: 0, overlap: 0 }
    const fixture: ConversationTimeline = {
      run, runs: [run], request: { text: "User requirement" }, conclusion: { text: "" }, counts, sections: [],
      checks: [], checksTruncated: false, findings: [], findingCount: 0,
      steps: [{ activityId: "4", number: 1, tool: "Read", action: "Inspect fixture", state: "running", recordedAt: run.createdAt, overlap: false }],
    }
    read.mockResolvedValue(fixture)
    const { queryClient } = renderWithProviders(<ConversationExploration conversationId="fixture" running />)
    fireEvent.click(await screen.findByRole("button", { name: "steps" }))
    fireEvent.click(await screen.findByText("Inspect fixture"))
    const drawer = await screen.findByRole("dialog")
    expect(within(drawer).queryByText("returnRecord")).not.toBeInTheDocument()
    act(() => { queryClient.setQueryData(["conversation-timeline", 7, "fixture", "", "", 1, ""], { ...fixture, steps: [{ ...fixture.steps[0], resultId: "8", state: "succeeded" }] }) })
    expect(await within(drawer).findByText("returnRecord")).toBeInTheDocument()
    expect(within(drawer).getByText("#8")).toBeInTheDocument()
  })
})
