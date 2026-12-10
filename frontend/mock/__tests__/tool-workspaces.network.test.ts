import { describe, expect, it } from "vitest"
import { setMockScenario } from "@/mock/scenarios"

const base = "http://localhost/v1/toolWorkspaces"
const get = (user = "7") => fetch(`${base}/notebook`, { headers: { "X-Workspace-Owner": user } })
const put = (document: unknown, revision = 0, mutationId = "11111111-1111-4111-8111-111111111111") => fetch(`${base}/notebook`, {
  method: "PUT", headers: { "Content-Type": "application/json", "X-Workspace-Owner": "7" },
  body: JSON.stringify({ revision, mutationId, document }),
})

describe("personal workspace mock network boundary", () => {
  it("persists deletion and revisions with account isolation and idempotent retries", async () => {
    setMockScenario("happy")
    expect((await (await get()).json()).document.notes).toHaveLength(1)
    const empty = { version: 1, notes: [], activeId: null }
    expect((await (await put(empty)).json()).revision).toBe(1)
    expect((await (await put(empty)).json()).revision).toBe(1)
    expect((await (await get()).json()).document).toEqual(empty)
    expect((await (await get("8")).json()).document.notes).toHaveLength(1)
    expect((await put(empty, 0, "22222222-2222-4222-8222-222222222222")).status).toBe(409)
    expect((await put({ ...empty, text: "different" }, 1)).status).toBe(409)
  })

  it("serves empty and stress states and surfaces failures and missing account binding", async () => {
    setMockScenario("empty")
    expect((await (await get()).json()).document).toBeNull()
    setMockScenario("stress")
    expect((await (await get()).json()).document.notes).toHaveLength(50)
    setMockScenario("error")
    expect((await get()).status).toBe(503)
    expect((await put({ version: 1 })).status).toBe(503)
    expect((await fetch(`${base}/notebook`)).status).toBe(403)
  })
})
