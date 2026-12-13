"use client"

import { withExplorationLifecycle } from "@/lib/artex/exploration-lifecycle"
import { useMemo } from "react"
import { useQuery } from "@tanstack/react-query"
import { useAuth } from "@/hooks/use-auth"
import { AITaskService } from "@/services/ai-task.service"
import { ExplorationGraph } from "@/components/ai/artex/exploration-graph"
import { Button } from "@/components/ui/button"
import { Skeleton } from "@/components/ui/skeleton"
import type { Edge, ExploreKind, TaskNode } from "@/types/artex-ai.types"

export function CodeAuditExploration({ taskId, workbenchKind = "code_audit" }: { taskId: string; workbenchKind?: "code_audit" | "internal_pentest" | "firmware_audit" }) {
  const user = useAuth().data?.user?.id
  const graph = useQuery({
    queryKey: ["workbench-exploration", user, workbenchKind, taskId],
    enabled: Boolean(user && taskId),
    queryFn: async () => {
      const task = await AITaskService.get(taskId)
      if (task.workbenchKind !== workbenchKind) throw new Error("此任务不属于当前工作台")
      return { ...await AITaskService.graph(taskId), taskGoal: task.goal, taskCreatedAt: task.createdAt, taskState: task.status }
    },
    refetchInterval: query => {
      const state = query.state.data?.execution?.state ?? query.state.data?.taskState
      return state && ["done", "ended", "failed", "timeout", "stopped", "interrupted"].includes(state) ? 30000 : 3000
    },
  })
  const data = useMemo(() => {
    const nodes: TaskNode[] = (graph.data?.nodes ?? []).map(node => ({ id: node.id, type: node.kind as ExploreKind, state: node.state, priority: node.priority, payload: JSON.stringify(node.payload), ts: node.createdAt, origin: node.inherited ? "inherited" : node.readOnly ? "evidence_projection" : workbenchKind, inherited: node.inherited, source_task_id: node.sourceTaskId, delete_reason: node.deleteReason }))
    if (nodes.length && !nodes.some(n => n.type === "goal" && !n.inherited) && graph.data?.taskGoal?.trim()) {
      // This is the actual task definition, not a fabricated successful goal.
      // No proof edge is inferred from task status or from a saved report.
      nodes.push({ id: `task-goal:${taskId}`, type: "goal", state: "unproven", priority: 0, payload: JSON.stringify({ text: graph.data.taskGoal, note: "来自任务定义；尚无图谱目标证明记录" }), origin: "task_definition", ts: graph.data.taskCreatedAt })
    }
    return withExplorationLifecycle(nodes, (graph.data?.edges ?? []).map(edge => ({ src: edge.source, dst: edge.target, rel: edge.relation as Edge["rel"] })), taskId, graph.data?.taskGoal ?? "", graph.data?.execution ?? { state: graph.data?.taskState ?? "pending" })
  }, [graph.data, workbenchKind, taskId])
  if (graph.error) return <div role="alert" className="p-4">探索图加载失败：{graph.error.message}<Button variant="link" onClick={() => void graph.refetch()}>重试</Button></div>
  if (graph.isPending) return <Skeleton className="h-[65vh] w-full" />
  return <div className="flex min-h-0 flex-col gap-2">
    <div className="flex items-center justify-between gap-2 text-sm text-muted-foreground"><span>展示整个任务的记录，包含各对话分段和共享证据。悬停高亮上下游，点击查看详情。</span><Button variant="ghost" size="sm" onClick={() => void graph.refetch()} disabled={graph.isFetching}>刷新</Button></div>
    {graph.data?.truncated && <p role="status" className="text-sm text-muted-foreground">当前图已达到节点显示上限，未显示部分不代表未执行。</p>}
    {graph.data?.projected && <p role="status" className="text-sm text-muted-foreground">部分链路依据已保存的审计阶段与源码证据还原，标为“证据还原”；原始记录与报告保持不变。</p>}
    <ExplorationGraph key={taskId} nodes={data.nodes} edges={data.edges} className="h-[65vh] min-h-80 border" emptyHint="暂无探索节点。与 Agent 对话后将显示实际登记的意图、事实与发现。" />
  </div>
}
