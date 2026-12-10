import { toolWorkspaceService, type ToolWorkspace, type ToolWorkspaceKind, type ToolWorkspaceUpdate } from "@/services/tool-workspace.service"
import { readStorageValue, writeJsonStorage } from "@/lib/browser-storage"
import { newRequestId } from "@/lib/request-id"
import { isNotebookDocument, isRepeaterDocument, newNotebookDocument, newRepeaterDocument, type ToolDocument } from "@/lib/tool-workspace-documents"

export interface WorkspaceState {
  document: ToolDocument
  revision: number
  ready: boolean
  dirty: boolean
  saving: boolean
  error: "load" | "save" | "conflict" | "invalid" | "limit" | null
  recoveryFailed: boolean
  reset: number
}

// Writes live outside the page component, so navigation cannot drop a debounce
// or create a second save queue. The recovery copy survives a browser restart.
export class ToolWorkspaceStore {
  private listeners = new Set<() => void>()
  private timer: ReturnType<typeof setTimeout> | undefined
  private loading: Promise<void> | undefined
  private pending: ToolWorkspaceUpdate | undefined
  private sequence = 0
  private cacheRead = false
  private state: WorkspaceState
  readonly storageKey: string

  constructor(readonly user: number, readonly kind: ToolWorkspaceKind) {
    this.storageKey = `skyshield:tool-workspace:v1:${user}:${kind}`
    this.state = { document: kind === "repeater" ? newRepeaterDocument() : newNotebookDocument(), revision: 0, ready: false, dirty: false, saving: false, error: null, recoveryFailed: false, reset: 0 }
  }
  private valid = (document: unknown): document is ToolDocument => this.kind === "repeater" ? isRepeaterDocument(document) : isNotebookDocument(document)
  getSnapshot = () => this.state
  subscribe = (listener: () => void) => { this.listeners.add(listener); return () => { this.listeners.delete(listener) } }
  private emit(update: Partial<WorkspaceState>) {
    this.state = { ...this.state, ...update }
    for (const listener of this.listeners) listener()
  }
  private recover() {
    const ok = writeJsonStorage(this.storageKey, { version: 1, revision: this.state.revision, document: this.state.document, dirty: this.state.dirty, pending: this.pending })
    if (this.state.recoveryFailed === ok) this.emit({ recoveryFailed: !ok })
  }
  private readCache() {
    if (this.cacheRead) return
    this.cacheRead = true
    const raw = readStorageValue(this.storageKey)
    if (!raw) return
    try {
      const cache = JSON.parse(raw)
      if (cache.version !== 1 || !Number.isSafeInteger(cache.revision) || cache.revision < 0 || typeof cache.dirty !== "boolean" || !this.valid(cache.document)) throw new Error("invalid recovery copy")
      if (cache.pending && typeof cache.pending.mutationId === "string" && cache.pending.revision === cache.revision && this.valid(cache.pending.document)) this.pending = cache.pending
      this.emit({ document: cache.document, revision: cache.revision, dirty: cache.dirty, ready: true })
    } catch { this.emit({ error: "invalid" }) }
  }
  private checked(remote: ToolWorkspace) {
    if (!Number.isSafeInteger(remote.revision) || remote.revision < 0 || (remote.document !== null && !this.valid(remote.document))) throw new Error("invalid workspace")
    return remote
  }
  load = (): Promise<void> => {
    if (this.loading) return this.loading
    this.readCache()
    if (this.state.saving) return Promise.resolve()
    const started = this.sequence
    this.loading = (async () => {
      try {
        const remote = this.checked(await toolWorkspaceService.get(this.user, this.kind))
        if (this.state.saving) return
        if (this.state.dirty) {
          if (this.pending && remote.mutationId === this.pending.mutationId) {
            const complete = JSON.stringify(this.state.document) === JSON.stringify(this.pending.document)
            this.pending = undefined
            this.emit({ revision: remote.revision, dirty: !complete, ready: true, error: null })
          } else if (remote.revision !== this.state.revision) {
            this.emit({ ready: true, error: "conflict" }); return
          } else this.emit({ ready: true, error: null })
        } else if (started === this.sequence) {
          this.pending = undefined
          this.emit({ document: remote.document === null ? this.state.document : remote.document as ToolDocument, revision: remote.revision, ready: true, error: null, reset: this.state.reset + 1 })
        }
        this.recover()
        if (this.state.dirty) this.schedule()
      } catch { this.emit({ error: "load" }) }
      finally { this.loading = undefined }
    })()
    return this.loading
  }
  update = (document: ToolDocument) => {
    if (!this.state.ready || !this.valid(document) || JSON.stringify(document) === JSON.stringify(this.state.document)) return
    this.sequence++
    this.emit({ document, dirty: true, error: this.state.error === "limit" ? null : this.state.error })
    this.recover()
    if (!this.state.error) this.schedule()
  }
  private schedule() {
    clearTimeout(this.timer)
    this.timer = setTimeout(() => { void this.flush() }, 400)
  }
  flush = async () => {
    clearTimeout(this.timer)
    if (!this.state.ready || !this.state.dirty || this.state.saving || this.state.error || this.loading) return
    this.pending ??= { revision: this.state.revision, mutationId: newRequestId(), document: this.state.document }
    const update = this.pending
    this.emit({ saving: true })
    this.recover()
    try {
      const remote = this.checked(await toolWorkspaceService.save(this.user, this.kind, update))
      if (remote.mutationId !== update.mutationId || remote.revision <= update.revision) throw new Error("invalid save receipt")
      const complete = JSON.stringify(this.state.document) === JSON.stringify(update.document)
      this.pending = undefined
      this.emit({ revision: remote.revision, dirty: !complete, saving: false, error: null })
      this.recover()
      if (!complete) this.schedule()
    } catch (error) {
      const status = (error as { response?: { status?: number } }).response?.status
      if (status === 400 || status === 413) { this.pending = undefined; this.recover() }
      this.emit({ saving: false, error: status === 409 ? "conflict" : status === 413 ? "limit" : "save" })
    }
  }
  retry = () => this.load()
  resolve = async (keepLocal: boolean) => {
    if (this.state.saving) return
    try {
      const remote = this.checked(await toolWorkspaceService.get(this.user, this.kind))
      this.pending = undefined
      this.emit({ document: keepLocal ? this.state.document : remote.document === null ? (this.kind === "repeater" ? newRepeaterDocument() : newNotebookDocument()) : remote.document as ToolDocument, revision: remote.revision, dirty: keepLocal, ready: true, error: null, reset: this.state.reset + (keepLocal ? 0 : 1) })
      this.recover()
      if (keepLocal) this.schedule()
    } catch { this.emit({ error: "load" }) }
  }
}

const stores = new Map<string, ToolWorkspaceStore>()
export function getToolWorkspaceStore(user: number, kind: ToolWorkspaceKind) {
  const key = `${user}:${kind}`
  let store = stores.get(key)
  if (!store) { store = new ToolWorkspaceStore(user, kind); stores.set(key, store) }
  return store
}
