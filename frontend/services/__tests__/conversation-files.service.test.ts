import { beforeEach, describe, expect, it, vi } from "vitest"
import { conversationFilesService } from "../conversation-files.service"

const fixture = vi.hoisted(() => ({ get: vi.fn() }))
vi.mock("@/lib/api-client", () => ({ api: { get: fixture.get } }))

describe("workspace file transport", () => {
  beforeEach(() => vi.resetAllMocks())

  it("keeps file paths in query parameters and scopes requests to the resource", async () => {
    fixture.get.mockResolvedValue({ data: { items: [], nextCursor: 100 } })
    const signal = new AbortController().signal
    await expect(conversationFilesService.list("session", "conversation", "reports/测试 & #", 50, signal)).resolves.toEqual({ items: [], nextCursor: 100 })
    expect(fixture.get).toHaveBeenCalledWith("/aiConversations/conversation/files", { params: { path: "reports/测试 & #", cursor: 50, pageSize: 50 }, signal })
    await conversationFilesService.list("task", "42")
    expect(fixture.get).toHaveBeenLastCalledWith("/aiTasks/42/files", { params: { path: "", cursor: 0, pageSize: 50 }, signal: undefined })
  })

  it("uses the authenticated binary client without the normal JSON timeout", async () => {
    const blob = new Blob([new Uint8Array([0, 255, 128])])
    fixture.get.mockResolvedValue({ data: blob })
    const signal = new AbortController().signal
    await expect(conversationFilesService.download("task", "42", "reports/原始.bin", signal)).resolves.toBe(blob)
    expect(fixture.get).toHaveBeenCalledWith("/aiTasks/42/files/download", { params: { path: "reports/原始.bin" }, responseType: "blob", timeout: 0, signal })
  })
})
