import { fireEvent, render, screen, waitFor, within } from "@testing-library/react"
import { beforeEach, describe, expect, it, vi } from "vitest"
import { NotebookWorkspace } from "../notebook-workspace"
import type { ToolWorkspace, ToolWorkspaceUpdate } from "@/services/tool-workspace.service"

const fixture = vi.hoisted(() => ({ user: 100, get: vi.fn(), save: vi.fn(), copy: vi.fn() }))
vi.mock("@/hooks/use-auth", () => ({ useAuth: () => ({ data: { user: { id: fixture.user } } }) }))
vi.mock("@/services/tool-workspace.service", () => ({ toolWorkspaceService: { get: fixture.get, save: fixture.save } }))
vi.mock("@/components/shared/editors/code-editor", () => ({ CodeEditor: ({ value, onChange }: { value: string; onChange: (value: string) => void }) => <textarea aria-label="markdownEditor" value={value} onChange={event => onChange(event.target.value)} /> }))

describe("personal Markdown notebook", () => {
  beforeEach(() => {
    fixture.user++
    vi.clearAllMocks()
    localStorage.clear()
    const data = new Map<number, ToolWorkspace>()
    fixture.get.mockImplementation(async (user: number) => data.get(user) ?? { name: "toolWorkspaces/notebook", revision: 0, mutationId: "", document: null, updatedAt: null })
    fixture.save.mockImplementation(async (user: number, _kind: string, update: ToolWorkspaceUpdate) => {
      const saved = { name: "toolWorkspaces/notebook", ...update, revision: update.revision + 1, updatedAt: new Date().toISOString() }
      data.set(user, saved)
      return saved
    })
    Object.defineProperty(window, "isSecureContext", { configurable: true, value: true })
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: fixture.copy.mockResolvedValue(undefined) } })
  })

  it("saves pasted Markdown, previews it safely, copies it and restores after navigation", async () => {
    const view = render(<NotebookWorkspace />)
    await waitFor(() => expect(screen.getByRole("button", { name: "newNote" })).toBeEnabled())
    fireEvent.click(screen.getByRole("button", { name: "newNote" }))
    const markdown = "# Project notes\n\n- [x] Saved\n\n```text\nexact pasted bytes\n```\n\n<script>window.notebookExecuted = true</script>\n\n[unsafe](javascript:alert(1))"
    fireEvent.change(screen.getByLabelText("noteTitle"), { target: { value: "Review notes" } })
    fireEvent.change(screen.getByLabelText("markdownEditor"), { target: { value: markdown } })
    fireEvent.click(screen.getByRole("button", { name: "preview" }))
    expect(screen.getByRole("heading", { name: "Project notes" })).toBeVisible()
    expect(screen.getByRole("checkbox")).toBeChecked()
    expect(document.querySelector("script")).toBeNull()
    expect(screen.getByText("unsafe").closest("a")).not.toHaveAttribute("href", expect.stringContaining("javascript:"))
    fireEvent.click(screen.getByRole("button", { name: "copy" }))
    await waitFor(() => expect(fixture.copy).toHaveBeenCalledWith(markdown))
    await screen.findByText("saved")
    view.unmount()
    render(<NotebookWorkspace />)
    expect(await screen.findByLabelText("noteTitle")).toHaveValue("Review notes")
    expect(await screen.findByLabelText("markdownEditor")).toHaveValue(markdown)
  })

  it("retains separate notes and removes one only after confirmation", async () => {
    render(<NotebookWorkspace />)
    await waitFor(() => expect(screen.getByRole("button", { name: "newNote" })).toBeEnabled())
    fireEvent.click(screen.getByRole("button", { name: "newNote" }))
    fireEvent.change(screen.getByLabelText("noteTitle"), { target: { value: "First" } })
    fireEvent.change(screen.getByLabelText("markdownEditor"), { target: { value: "first text" } })
    fireEvent.click(screen.getByRole("button", { name: "newNote" }))
    fireEvent.change(screen.getByLabelText("noteTitle"), { target: { value: "Second" } })
    fireEvent.click(screen.getByRole("button", { name: "First" }))
    expect(screen.getByLabelText("markdownEditor")).toHaveValue("first text")
    fireEvent.click(screen.getByRole("button", { name: "delete" }))
    fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "cancel" }))
    expect(screen.getByRole("button", { name: "First" })).toBeVisible()
    fireEvent.click(screen.getByRole("button", { name: "delete" }))
    fireEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "delete" }))
    await waitFor(() => expect(screen.queryByRole("button", { name: "First" })).not.toBeInTheDocument())
    expect(screen.getByLabelText("noteTitle")).toHaveValue("Second")
    await screen.findByText("saved")
  })

  it("does not expose notes after an account switch", async () => {
    const view = render(<NotebookWorkspace />)
    await waitFor(() => expect(screen.getByRole("button", { name: "newNote" })).toBeEnabled())
    fireEvent.click(screen.getByRole("button", { name: "newNote" }))
    fireEvent.change(screen.getByLabelText("noteTitle"), { target: { value: "Private note" } })
    fixture.user++
    view.rerender(<NotebookWorkspace />)
    await screen.findByText("empty")
    expect(screen.queryByDisplayValue("Private note")).not.toBeInTheDocument()
  })
})
