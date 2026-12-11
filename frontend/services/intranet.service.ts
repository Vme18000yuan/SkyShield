import { api } from "@/lib/api-client"
import type { IntranetCapabilities, IntranetCollections, IntranetGraph, IntranetOverview, IntranetProject, IntranetProjectInput, IntranetRun, IntranetScan, IntranetScanInput, IntranetScopeUpdate } from "@/types/intranet.types"

const identifier = (id: string) => { if (!/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/.test(id)) throw new Error("无效的内网资源 ID"); return id }
const base = (id: string) => `/intranetProjects/${identifier(id)}`
export const IntranetService = {
  capabilities: async () => (await api.get<IntranetCapabilities>("/intranetCapabilities")).data,
  overview: async (organizationId = 0, projectId = "") => (await api.get<IntranetOverview>("/intranetOverview", { params: { organizationId: organizationId || undefined, projectId: projectId || undefined } })).data,
  projects: async (page = 1, pageSize = 20, organizationId = 0) => (await api.get<{ projects: IntranetProject[]; totalSize: number }>("/intranetProjects", { params: { page, pageSize, organizationId: organizationId || undefined } })).data,
  project: async (id: string) => (await api.get<IntranetProject>(base(id))).data,
  create: async (input: IntranetProjectInput) => (await api.post<IntranetProject>("/intranetProjects", input)).data,
  updateScope: async ({ id, input }: { id: string; input: IntranetScopeUpdate }) =>
    (await api.put<IntranetProject>(`${base(id)}/scope`, input)).data,
  remove: async (id: string) => { await api.delete(base(id)) },
  collection: async <K extends keyof IntranetCollections>(id: string, kind: K, page = 1, pageSize = 20, scanId = ""): Promise<{ items: IntranetCollections[K][]; totalSize: number }> => {
    const result = (await api.get<Record<K, IntranetCollections[K][]> & { totalSize: number }>(`${base(id)}/${kind}`, { params: { page, pageSize, scanId: scanId || undefined } })).data
    if (!Array.isArray(result[kind]) || !Number.isSafeInteger(result.totalSize)) throw new Error("内网列表响应格式无效")
    return { items: result[kind], totalSize: result.totalSize }
  },
  scan: async ({ id, input }: { id: string; input: IntranetScanInput }) => (await api.post<IntranetScan>(`${base(id)}/scans`, { ...input, requestId: identifier(input.requestId) })).data,
  cancel: async ({ id, scan }: { id: string; scan: string }) => (await api.post<IntranetScan>(`${base(id)}/scans/${identifier(scan)}/cancel`, {})).data,
  cancelScans: async (id: string) => (await api.post<{ requestedCount: number }>(`${base(id)}/scans/cancel`, {})).data,
  getScan: async (id: string, scan: string) => (await api.get<IntranetScan>(`${base(id)}/scans/${identifier(scan)}`)).data,
  graph: async (id: string, kind: "topology") => (await api.get<IntranetGraph>(`${base(id)}/${kind}`)).data,
  runs: async (id: string) => (await api.get<{ runs: IntranetRun[] }>(`${base(id)}/runs`)).data,
  createRun: async (id: string, input: { requestId: string; goal: string; llmProfileIds: string[]; conversation?: boolean }) => (await api.post<IntranetRun>(`${base(id)}/runs`, { ...input, requestId: identifier(input.requestId) })).data,
}
