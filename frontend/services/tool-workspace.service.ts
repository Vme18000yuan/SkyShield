import { api } from "@/lib/api-client"

export type ToolWorkspaceKind = "repeater" | "notebook"
export interface ToolWorkspace {
  name: string
  revision: number
  mutationId: string
  document: unknown
  updatedAt: string | null
}
export interface ToolWorkspaceUpdate { revision: number; mutationId: string; document: unknown }
const config = (user: number) => ({ headers: { "X-Workspace-Owner": String(user) } })

export const toolWorkspaceService = {
  get: async (user: number, kind: ToolWorkspaceKind) => (await api.get<ToolWorkspace>(`/toolWorkspaces/${kind}`, config(user))).data,
  save: async (user: number, kind: ToolWorkspaceKind, update: ToolWorkspaceUpdate) =>
    (await api.put<ToolWorkspace>(`/toolWorkspaces/${kind}`, update, config(user))).data,
}
