import { beforeEach, describe, expect, it, vi } from "vitest"
import { intranetChatAPI } from "../intranet-chat.service"
import { IntranetService } from "../intranet.service"

const fixture = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn(), remove: vi.fn(), task: vi.fn(), detail: vi.fn() }))
vi.mock("@/lib/api-client", () => ({ api: { get: fixture.get, post: fixture.post, delete: fixture.remove }, getErrorMessage: (error: Error) => error.message }))
vi.mock("../artex-ai.service", () => ({ api: { activityDetail: fixture.detail } }))
vi.mock("../ai-task.service", () => ({ AITaskService: { get: fixture.task } }))
const id = "11111111-1111-4111-8111-111111111111"

describe("intranet project and shared chat boundaries", () => {
  beforeEach(() => {
    vi.resetAllMocks()
    fixture.get.mockResolvedValue({ data: {} })
    fixture.post.mockResolvedValue({ data: { taskId: "42" } })
    fixture.remove.mockResolvedValue({})
    fixture.task.mockResolvedValue({ id: "42", workbenchKind: "internal_pentest", displayName: "内网评估", llmProfileIds: [] })
  })
  it("creates a project-bound draft and namespaces its shared conversation ID", async () => {
    await expect(intranetChatAPI.createConversation("internal_pentest", "分析网络证据", "model", { projectId: id, revisionId: "", requestId: id })).resolves.toMatchObject({ id: "intranet:42", agent_key: "internal_pentest" })
    expect(fixture.post).toHaveBeenCalledExactlyOnceWith(`/intranetProjects/${id}/runs`, { conversation: true, requestId: id, goal: "分析网络证据", llmProfileIds: ["model"] })
    await expect(intranetChatAPI.createConversation("internal_pentest", "无项目")).rejects.toThrow("选择内网项目")
  })
  it("strips the shared namespace before addressing task transcripts", async () => {
    await intranetChatAPI.sendConversationMessage("intranet:42:7", "检查已采集证据")
    expect(fixture.get).toHaveBeenCalledWith("/intranetConversations/42")
    expect(fixture.post).toHaveBeenCalledWith("/aiTasks/42/mainChat", { message: "检查已采集证据", segment: 7 })
    await intranetChatAPI.stopConversation("intranet:42:7")
    expect(fixture.post).toHaveBeenLastCalledWith("/aiTasks/42/mainChat/stop", {})
  })
  it("keeps task-page creations out of the shared conversation rail", async () => {
    await IntranetService.createRun(id, { requestId: id, goal: "后台评估", llmProfileIds: [] })
    expect(fixture.post).toHaveBeenCalledExactlyOnceWith(`/intranetProjects/${id}/runs`, { requestId: id, goal: "后台评估", llmProfileIds: [] })
  })
  it("rejects deleted conversations and another workbench before posting", async () => {
    fixture.get.mockRejectedValueOnce(new Error("对话已删除"))
    await expect(intranetChatAPI.sendConversationMessage("intranet:42", "继续")).rejects.toThrow("对话已删除")
    fixture.task.mockResolvedValue({ id: "42", workbenchKind: "code_audit" })
    await expect(intranetChatAPI.sendConversationMessage("intranet:42", "继续")).rejects.toThrow("不属于内网")
    await expect(intranetChatAPI.sendConversationMessage("42", "继续")).rejects.toThrow("无效")
    expect(fixture.post).not.toHaveBeenCalled()
  })
  it("deletes the conversation resource while retaining its project task", async () => {
    expect(await intranetChatAPI.deleteConversation!("intranet:42")).toEqual({ items: [{ id: "intranet:42", ok: true }] })
    expect(fixture.remove).toHaveBeenCalledExactlyOnceWith("/intranetConversations/42", { params: { deleteVulnerabilities: false } })
    expect(fixture.post).not.toHaveBeenCalled()
  })
  it("rejects invalid scoped IDs before HTTP", async () => {
    await expect(IntranetService.cancel({ id, scan: "../another" })).rejects.toThrow("资源 ID")
    expect(fixture.post).not.toHaveBeenCalled()
  })
})
