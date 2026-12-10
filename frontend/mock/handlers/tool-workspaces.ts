import { http, HttpResponse } from "msw"
import { getMockScenario } from "@/mock/scenarios"
import type { ToolWorkspace, ToolWorkspaceUpdate } from "@/services/tool-workspace.service"

const documents = new Map<string, ToolWorkspace>()
export function resetMockToolWorkspaces() { documents.clear() }

function current(kind: string, user: string) {
  const scenario = getMockScenario()
  const key = `${scenario}:${user}:${kind}`
  const existing = documents.get(key)
  if (existing) return existing
  const notes = kind === "notebook" && scenario !== "empty" ? Array.from({ length: scenario === "stress" ? 50 : 1 }, (_, index) => ({ id: `sample-${index}`, title: `Note ${index + 1}`, markdown: "# Project notes\n\n- [ ] Review documentation\n- [x] Save a draft\n\n```text\nCopy and paste supported\n```", updatedAt: "2026-12-10T00:00:00Z" })) : []
  return { name: `toolWorkspaces/${kind}`, revision: 0, mutationId: "", document: notes.length ? { version: 1, notes, activeId: notes[0].id } : null, updatedAt: null }
}
const path = "*/v1/toolWorkspaces/:workspace"
export const toolWorkspaceHandlers = [
  http.get(path, ({ params, request }) => {
    const kind = String(params.workspace), user = request.headers.get("X-Workspace-Owner")
    if (!user) return HttpResponse.json({ message: "Workspace account changed" }, { status: 403 })
    if (!["repeater", "notebook"].includes(kind)) return HttpResponse.json({ message: "Invalid workspace" }, { status: 400 })
    if (getMockScenario() === "error") return HttpResponse.json({ message: "Workspace unavailable" }, { status: 503 })
    return HttpResponse.json(current(kind, user))
  }),
  http.put(path, async ({ params, request }) => {
    const kind = String(params.workspace), user = request.headers.get("X-Workspace-Owner")
    if (!user) return HttpResponse.json({ message: "Workspace account changed" }, { status: 403 })
    if (!["repeater", "notebook"].includes(kind)) return HttpResponse.json({ message: "Invalid workspace" }, { status: 400 })
    if (getMockScenario() === "error") return HttpResponse.json({ message: "Workspace unavailable" }, { status: 503 })
    const update = await request.json() as ToolWorkspaceUpdate
    const previous = current(kind, user)
    if (previous.mutationId === update.mutationId && JSON.stringify(previous.document) === JSON.stringify(update.document)) return HttpResponse.json(previous)
    if (update.revision !== previous.revision || update.mutationId === previous.mutationId) return HttpResponse.json({ message: "Workspace changed" }, { status: 409 })
    const next = { ...previous, ...update, revision: previous.revision + 1, updatedAt: new Date().toISOString() }
    documents.set(`${getMockScenario()}:${user}:${kind}`, next)
    return HttpResponse.json(next)
  }),
]
