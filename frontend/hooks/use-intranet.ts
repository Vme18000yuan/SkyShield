"use client"

import { useQuery } from "@tanstack/react-query"
import { useAuth } from "@/hooks/use-auth"
import { useResourceMutation } from "@/hooks/_shared/create-resource-mutation"
import { IntranetService } from "@/services/intranet.service"
import type { IntranetCollections } from "@/types/intranet.types"

export function useIntranetProjects(page = 1, pageSize = 20, organizationId = 0) {
  const user = useAuth().data?.user?.id
  return useQuery({ queryKey: ["intranet", user, "projects", organizationId, page, pageSize], queryFn: () => IntranetService.projects(page, pageSize, organizationId), enabled: Boolean(user), refetchInterval: 10000 })
}
export function useIntranetProject(id: string) {
  const user = useAuth().data?.user?.id
  return useQuery({ queryKey: ["intranet", user, "project", id], queryFn: () => IntranetService.project(id), enabled: Boolean(user && id), refetchInterval: 10000 })
}
export function useIntranetOverview(org = 0, project = "") {
  const user = useAuth().data?.user?.id
  return useQuery({ queryKey: ["intranet", user, "overview", org, project], queryFn: () => IntranetService.overview(org, project), enabled: Boolean(user), refetchInterval: 5000 })
}
export function useIntranetCapabilities() {
  const user = useAuth().data?.user?.id
  return useQuery({ queryKey: ["intranet", user, "capabilities"], queryFn: IntranetService.capabilities, enabled: Boolean(user), staleTime: 30000 })
}
export function useIntranetCollection<K extends keyof IntranetCollections>(id: string, kind: K, page = 1, pageSize = 20, scanId = "") {
  const user = useAuth().data?.user?.id
  return useQuery({ queryKey: ["intranet", user, id, kind, page, pageSize, scanId], queryFn: () => IntranetService.collection(id, kind, page, pageSize, scanId), enabled: Boolean(user && id), refetchInterval: 5000 })
}
export function useIntranetGraph(id: string, kind: "topology") {
  const user = useAuth().data?.user?.id
  return useQuery({ queryKey: ["intranet", user, id, kind], queryFn: () => IntranetService.graph(id, kind), enabled: Boolean(user && id), refetchInterval: 10000 })
}
export function useIntranetScan(id: string, scan: string) {
  const user = useAuth().data?.user?.id
  return useQuery({ queryKey: ["intranet", user, id, "scan", scan], queryFn: () => IntranetService.getScan(id, scan), enabled: Boolean(user && id && scan), refetchInterval: 5000 })
}
export function useIntranetRuns(id: string) {
  const user = useAuth().data?.user?.id
  return useQuery({ queryKey: ["intranet", user, id, "runs"], queryFn: () => IntranetService.runs(id), enabled: Boolean(user && id), refetchInterval: 5000 })
}

export function useUpdateIntranetScope() {
  const user = useAuth().data?.user?.id
  const projects = { queryKey: ["intranet", user, "projects"] }
  return useResourceMutation({
    mutationFn: IntranetService.updateScope,
    invalidate: [projects, ({ data }) => ({ queryKey: ["intranet", user, data.id, "topology"] })],
    onSuccess: async ({ data, queryClient, toast }) => {
      queryClient.setQueryData(["intranet", user, "project", data.id], data)
      toast.success("intranet.scopeSaved")
    },
    onError: ({ queryClient }) => queryClient.invalidateQueries(projects),
  })
}

export function useIntranetMutations() {
  const invalidate = [{ queryKey: ["intranet"] }, { queryKey: ["ai-tasks"] }]
  const create = useResourceMutation({ mutationFn: IntranetService.create, loadingToast: { key: "intranet.submitting", id: "intranet-create" }, invalidate, onSuccess: ({ toast }) => toast.success("intranet.projectCreated") })
  const remove = useResourceMutation({ mutationFn: IntranetService.remove, loadingToast: { key: "intranet.submitting", id: id => `intranet-remove-${id}` }, invalidate, onSuccess: ({ toast }) => toast.success("intranet.projectRemoved") })
  const scan = useResourceMutation({ mutationFn: IntranetService.scan, loadingToast: { key: "intranet.submitting", id: ({ id }) => `intranet-scan-${id}` }, invalidate, onSuccess: ({ toast }) => toast.success("intranet.scanQueued") })
  const cancel = useResourceMutation({ mutationFn: IntranetService.cancel, loadingToast: { key: "intranet.submitting", id: ({ scan }) => `intranet-cancel-${scan}` }, invalidate, onSuccess: ({ toast }) => toast.success("intranet.cancelRequested") })
  const cancelScans = useResourceMutation({ mutationFn: IntranetService.cancelScans, loadingToast: { key: "intranet.submitting", id: id => `intranet-stop-${id}` }, invalidate, onSuccess: ({ toast }) => toast.success("intranet.cancelRequested") })
  return { create, remove, scan, cancel, cancelScans }
}
