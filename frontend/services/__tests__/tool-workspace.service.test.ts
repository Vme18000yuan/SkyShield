import { describe, expect, it, vi } from "vitest"
import { toolWorkspaceService } from "../tool-workspace.service"

const transport = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn() }))
vi.mock("@/lib/api-client", () => ({ api: transport }))

describe("personal tool workspace transport", () => {
  it("binds reads and delayed saves to the editing account", async () => {
    transport.get.mockResolvedValue({ data: { revision: 0, document: null } })
    await toolWorkspaceService.get(7, "notebook")
    expect(transport.get).toHaveBeenCalledWith("/toolWorkspaces/notebook", { headers: { "X-Workspace-Owner": "7" } })
    const input = { revision: 2, mutationId: "test", document: { version: 1 } }
    transport.put.mockResolvedValue({ data: { revision: 3 } })
    await toolWorkspaceService.save(7, "repeater", input)
    expect(transport.put).toHaveBeenCalledWith("/toolWorkspaces/repeater", input, { headers: { "X-Workspace-Owner": "7" } })
  })
})
