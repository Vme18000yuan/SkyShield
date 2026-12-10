import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { ToolWorkspaceStore } from "../tool-workspace-store"
import { newRepeaterDocument, type RepeaterDocument } from "../tool-workspace-documents"
import type { ToolWorkspace, ToolWorkspaceUpdate } from "@/services/tool-workspace.service"

const transport = vi.hoisted(() => ({ get: vi.fn(), save: vi.fn() }))
vi.mock("@/services/tool-workspace.service", () => ({ toolWorkspaceService: transport }))
const document = (text: string): RepeaterDocument => {
  const value = newRepeaterDocument()
  value.tabs[0].draft.rawRequest = text
  return value
}
const empty = (): ToolWorkspace => ({ name: "toolWorkspaces/repeater", revision: 0, mutationId: "", document: null, updatedAt: null })
const receipt = (update: ToolWorkspaceUpdate): ToolWorkspace => ({ ...empty(), ...update, revision: update.revision + 1 })

describe("tool workspace autosave", () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.resetAllMocks()
    localStorage.clear()
    transport.get.mockResolvedValue(empty())
    transport.save.mockImplementation(async (_user, _kind, update) => receipt(update))
  })
  afterEach(() => { vi.clearAllTimers(); vi.useRealTimers(); vi.restoreAllMocks() })

  it("recovers unsent, incomplete Raw exactly after navigation or browser restart", async () => {
    const first = new ToolWorkspaceStore(7, "repeater")
    await first.load()
    const raw = "POST /draft HTTP/1.1\r\nHost: example.test\r\n\r\n中文\u0000\npartial"
    first.update(document(raw))
    expect(JSON.parse(localStorage.getItem(first.storageKey)!).document.tabs[0].draft.rawRequest).toBe(raw)
    expect(transport.save).not.toHaveBeenCalled()
    const restored = new ToolWorkspaceStore(7, "repeater")
    await restored.load()
    expect((restored.getSnapshot().document as RepeaterDocument).tabs[0].draft.rawRequest).toBe(raw)
    await restored.flush()
    expect(restored.getSnapshot()).toMatchObject({ dirty: false, revision: 1 })
    expect(transport.save).toHaveBeenCalledWith(7, "repeater", expect.objectContaining({ document: document(raw) }))
  })

  it("serializes saves and preserves typing while an earlier save is pending", async () => {
    const store = new ToolWorkspaceStore(7, "repeater")
    await store.load()
    let finish!: (value: ToolWorkspace) => void
    transport.save.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    store.update(document("first"))
    const saving = store.flush()
    const first = transport.save.mock.calls[0][2]
    store.update(document("latest"))
    await store.flush()
    expect(transport.save).toHaveBeenCalledTimes(1)
    finish(receipt(first)); await saving
    expect(store.getSnapshot()).toMatchObject({ dirty: true, revision: 1, document: document("latest") })
    await store.flush()
    expect(transport.save.mock.calls[1][2]).toMatchObject({ revision: 1, document: document("latest") })
    expect(transport.save.mock.calls[1][2].mutationId).not.toBe(first.mutationId)
    expect(store.getSnapshot()).toMatchObject({ dirty: false, revision: 2 })
  })

  it("recognizes a committed save whose acknowledgement was lost", async () => {
    const store = new ToolWorkspaceStore(7, "repeater")
    await store.load()
    let committed!: ToolWorkspace
    transport.save.mockImplementationOnce(async (_user, _kind, update) => { committed = receipt(update); throw new Error("connection lost") })
    store.update(document("saved on server"))
    await store.flush()
    expect(store.getSnapshot().error).toBe("save")
    transport.get.mockImplementation(async () => committed)
    const restored = new ToolWorkspaceStore(7, "repeater")
    await restored.load()
    expect(restored.getSnapshot()).toMatchObject({ revision: 1, dirty: false, error: null, document: document("saved on server") })
    expect(transport.save).toHaveBeenCalledTimes(1)
  })

  it("does not overwrite another window without an explicit conflict choice", async () => {
    const store = new ToolWorkspaceStore(7, "repeater")
    await store.load()
    store.update(document("local"))
    transport.save.mockRejectedValueOnce({ response: { status: 409 } })
    await store.flush()
    expect(store.getSnapshot().error).toBe("conflict")
    await vi.advanceTimersByTimeAsync(2000)
    expect(transport.save).toHaveBeenCalledTimes(1)
    transport.get.mockResolvedValue({ ...empty(), revision: 3, document: document("other window") })
    await store.resolve(true)
    await store.flush()
    expect(transport.save.mock.calls[1][2]).toMatchObject({ revision: 3, document: document("local") })
    await store.resolve(false)
    expect(store.getSnapshot()).toMatchObject({ dirty: false, document: document("other window") })
  })

  it("keeps local edits when initial load or quota storage fails and isolates accounts", async () => {
    const store = new ToolWorkspaceStore(7, "repeater")
    await store.load()
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("quota") })
    store.update(document("keep in memory"))
    transport.save.mockRejectedValue(new Error("offline"))
    await store.flush()
    expect(store.getSnapshot()).toMatchObject({ document: document("keep in memory"), dirty: true, recoveryFailed: true, error: "save" })
    const other = new ToolWorkspaceStore(8, "repeater")
    await other.load()
    expect(other.getSnapshot().document).toEqual(newRepeaterDocument())
    expect(other.storageKey).not.toBe(store.storageKey)
    transport.get.mockRejectedValue(new Error("offline"))
    const unloaded = new ToolWorkspaceStore(9, "notebook")
    await unloaded.load()
    expect(unloaded.getSnapshot()).toMatchObject({ ready: false, error: "load" })
  })

  it("can save corrected content after a definitive size rejection", async () => {
    const store = new ToolWorkspaceStore(7, "repeater")
    await store.load()
    store.update(document("rejected"))
    transport.save.mockRejectedValueOnce({ response: { status: 413 } })
    await store.flush()
    store.update(document("smaller"))
    await store.retry()
    await store.flush()
    expect(transport.save.mock.calls[1][2].document).toEqual(document("smaller"))
  })
})
