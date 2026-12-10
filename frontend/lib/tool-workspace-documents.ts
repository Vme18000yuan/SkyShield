import type { RepeaterDraft } from "@/types/http-repeater.types"

export interface SavedReplayTab { id: string; number: number; draft: RepeaterDraft }
export interface RepeaterDocument { version: 1; tabs: SavedReplayTab[]; activeId: string; sequence: number }
export interface NotebookNote { id: string; title: string; markdown: string; updatedAt: string }
export interface NotebookDocument { version: 1; notes: NotebookNote[]; activeId: string | null }
export type ToolDocument = RepeaterDocument | NotebookDocument

export const newRepeaterDocument = (): RepeaterDocument => ({ version: 1, tabs: [{ id: "1", number: 1, draft: { scheme: "auto", rawRequest: "", timeoutSeconds: 15, verifyTls: true, autoContentLength: true } }], activeId: "1", sequence: 1 })
export const newNotebookDocument = (): NotebookDocument => ({ version: 1, notes: [], activeId: null })

const record = (value: unknown): value is Record<string, unknown> => value !== null && typeof value === "object" && !Array.isArray(value)
const positive = (value: unknown): value is number => Number.isSafeInteger(value) && Number(value) > 0
export function isRepeaterDocument(value: unknown): value is RepeaterDocument {
  if (!record(value) || value.version !== 1 || !Array.isArray(value.tabs) || value.tabs.length < 1 || value.tabs.length > 6 || !positive(value.sequence)) return false
  const ids = new Set<string>()
  for (const tab of value.tabs) {
    if (!record(tab) || !positive(tab.number) || tab.number > value.sequence || tab.id !== String(tab.number) || ids.has(String(tab.id)) || !record(tab.draft)) return false
    ids.add(String(tab.id))
    const draft = tab.draft
    if (!["auto", "http", "https"].includes(String(draft.scheme)) || typeof draft.rawRequest !== "string" || typeof draft.autoContentLength !== "boolean" || typeof draft.verifyTls !== "boolean" || typeof draft.timeoutSeconds !== "number" || draft.timeoutSeconds < 1 || draft.timeoutSeconds > 60) return false
  }
  return typeof value.activeId === "string" && ids.has(value.activeId)
}
export function isNotebookDocument(value: unknown): value is NotebookDocument {
  if (!record(value) || value.version !== 1 || !Array.isArray(value.notes)) return false
  const ids = new Set<string>()
  for (const note of value.notes) {
    if (!record(note) || typeof note.id !== "string" || !note.id || ids.has(note.id) || typeof note.title !== "string" || typeof note.markdown !== "string" || typeof note.updatedAt !== "string" || !Number.isFinite(Date.parse(note.updatedAt))) return false
    ids.add(note.id)
  }
  return value.notes.length ? typeof value.activeId === "string" && ids.has(value.activeId) : value.activeId === null
}
