import { api } from "@/lib/api-client"

export type WorkspaceFileScope = "session" | "task"

export interface ConversationFile {
  displayName: string
  path: string
  kind: "file" | "directory"
  size: number
  modifiedAt: string
}

export interface ConversationFilePage {
  items: ConversationFile[]
  nextCursor?: number
}

const base = (scope: WorkspaceFileScope, id: string) => `/${scope === "task" ? "aiTasks" : "aiConversations"}/${encodeURIComponent(id)}/files`

export const conversationFilesService = {
  list: async (scope: WorkspaceFileScope, id: string, path = "", cursor = 0, signal?: AbortSignal) =>
    (await api.get<ConversationFilePage>(base(scope, id), { params: { path, cursor, pageSize: 50 }, signal })).data,
  download: async (scope: WorkspaceFileScope, id: string, path: string, signal?: AbortSignal) =>
    (await api.get<Blob>(`${base(scope, id)}/download`, { params: { path }, responseType: "blob", timeout: 0, signal })).data,
  delete: async (scope: WorkspaceFileScope, id: string, path: string, kind: ConversationFile["kind"]) => {
    await api.delete(base(scope, id), { params: { path, kind } })
  },
}
