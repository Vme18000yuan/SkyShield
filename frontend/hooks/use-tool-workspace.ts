"use client"

import * as React from "react"
import { getToolWorkspaceStore } from "@/lib/tool-workspace-store"
import type { ToolWorkspaceKind } from "@/services/tool-workspace.service"

export function useToolWorkspace(user: number, kind: ToolWorkspaceKind) {
  const store = React.useMemo(() => getToolWorkspaceStore(user, kind), [user, kind])
  const state = React.useSyncExternalStore(store.subscribe, store.getSnapshot, store.getSnapshot)
  React.useEffect(() => {
    void store.load()
    const flush = () => { void store.flush() }
    const retry = () => { void store.retry() }
    window.addEventListener("pagehide", flush)
    window.addEventListener("online", retry)
    return () => { window.removeEventListener("pagehide", flush); window.removeEventListener("online", retry); flush() }
  }, [store])
  return { ...state, store }
}
