import { fireEvent, render, screen, waitFor } from "@testing-library/react"
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { beforeEach, describe, expect, it, vi } from "vitest"
import { ConversationFiles } from "../conversation-files"
import type { ConversationFile } from "@/services/conversation-files.service"

const fixture = vi.hoisted(() => ({ list: vi.fn(), download: vi.fn(), save: vi.fn(), error: vi.fn() }))
vi.mock("@/services/conversation-files.service", () => ({ conversationFilesService: { list: fixture.list, download: fixture.download } }))
vi.mock("@/lib/file-save-utils", () => ({ saveBlobAsFile: fixture.save }))
vi.mock("@/hooks/use-auth", () => ({ useAuth: () => ({ data: { user: { id: 1 } } }) }))
vi.mock("sonner", () => ({ toast: { error: fixture.error } }))

const report: ConversationFile = { displayName: "测试 report.pdf", path: "reports/测试 report.pdf", kind: "file", size: 300000, modifiedAt: "2026-12-10T00:00:00Z" }
const directory: ConversationFile = { ...report, displayName: "reports", path: "reports", kind: "directory", size: 0 }
const client = () => new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } })

async function openFiles() {
  fireEvent.click(screen.getByRole("button", { name: "title" }))
  await screen.findByRole("dialog")
}

describe("conversation workspace downloads", () => {
  beforeEach(() => {
    vi.resetAllMocks()
    fixture.list.mockResolvedValue({ items: [] })
  })

  it("loads on demand, browses directories and saves the original file", async () => {
    fixture.list.mockImplementation(async (_scope, _id, path) => ({ items: path ? [report] : [directory] }))
    const blob = new Blob([new Uint8Array(300000)], { type: "application/octet-stream" })
    fixture.download.mockResolvedValue(blob)
    render(<QueryClientProvider client={client()}><ConversationFiles scope="session" scopeId="conversation-1" running={false} /></QueryClientProvider>)
    expect(fixture.list).not.toHaveBeenCalled()
    await openFiles()
    fireEvent.click(await screen.findByRole("button", { name: "reports" }))
    fireEvent.click(await screen.findByRole("button", { name: 'downloadFile:{"name":"测试 report.pdf"}' }))
    await waitFor(() => expect(fixture.save).toHaveBeenCalledWith(blob, report.displayName))
    expect(fixture.download).toHaveBeenCalledWith("session", "conversation-1", report.path, expect.any(AbortSignal))
    fireEvent.click(screen.getByRole("button", { name: "parent" }))
    await screen.findByRole("button", { name: "reports" })
    expect(screen.getByRole("button", { name: "parent" })).toBeDisabled()
  })

  it("pages and refreshes task files without reusing another conversation's content", async () => {
    fixture.list.mockImplementation(async (_scope, id, _path, cursor) => id === "42" ? cursor ? { items: [report] } : { items: [directory], nextCursor: 50 } : { items: [] })
    const cache = client()
    const view = render(<QueryClientProvider client={cache}><ConversationFiles scope="task" scopeId="42" running={true} /></QueryClientProvider>)
    await openFiles()
    expect(await screen.findByText("running")).toBeVisible()
    await screen.findByRole("button", { name: "reports" })
    fireEvent.click(screen.getByRole("button", { name: "next" }))
    await screen.findByText(report.displayName)
    expect(fixture.list).toHaveBeenCalledWith("task", "42", "", 50, expect.any(AbortSignal))
    expect(screen.getByRole("button", { name: "next" })).toBeDisabled()
    fireEvent.click(screen.getByRole("button", { name: "previous" }))
    await screen.findByRole("button", { name: "reports" })
    await waitFor(() => expect(screen.getByRole("button", { name: "refresh" })).toBeEnabled())
    const before = fixture.list.mock.calls.length
    fireEvent.click(screen.getByRole("button", { name: "refresh" }))
    await waitFor(() => expect(fixture.list.mock.calls.length).toBeGreaterThan(before))
    view.rerender(<QueryClientProvider client={cache}><ConversationFiles scope="session" scopeId="other-conversation" running={false} /></QueryClientProvider>)
    await screen.findByText("empty")
    expect(screen.queryByRole("button", { name: "reports" })).not.toBeInTheDocument()
    expect(fixture.list).toHaveBeenCalledWith("session", "other-conversation", "", 0, expect.any(AbortSignal))
  })

  it("reports download failures without saving an error body as a file", async () => {
    fixture.list.mockResolvedValue({ items: [report] })
    fixture.download.mockRejectedValue(new Error("file removed"))
    render(<QueryClientProvider client={client()}><ConversationFiles scope="session" scopeId="conversation-1" running={false} /></QueryClientProvider>)
    await openFiles()
    fireEvent.click(await screen.findByRole("button", { name: 'downloadFile:{"name":"测试 report.pdf"}' }))
    await waitFor(() => expect(fixture.error).toHaveBeenCalledWith("downloadFailed", expect.any(Object)))
    expect(fixture.save).not.toHaveBeenCalled()
    expect(screen.getByRole("button", { name: 'downloadFile:{"name":"测试 report.pdf"}' })).toBeEnabled()
  })

  it("can refresh a failed listing and aborts downloads when leaving the conversation", async () => {
    fixture.list.mockRejectedValueOnce(new Error("offline")).mockResolvedValue({ items: [report] })
    fixture.download.mockImplementation(() => new Promise(() => {}))
    const view = render(<QueryClientProvider client={client()}><ConversationFiles scope="task" scopeId="42" running={false} /></QueryClientProvider>)
    await openFiles()
    expect(await screen.findByRole("alert")).toHaveTextContent("loadFailed")
    fireEvent.click(screen.getByRole("button", { name: "refresh" }))
    fireEvent.click(await screen.findByRole("button", { name: 'downloadFile:{"name":"测试 report.pdf"}' }))
    const signal = fixture.download.mock.calls[0][3] as AbortSignal
    expect(signal.aborted).toBe(false)
    view.unmount()
    expect(signal.aborted).toBe(true)
    expect(fixture.save).not.toHaveBeenCalled()
  })
})
