import { fireEvent, render, screen } from "@testing-library/react"
import { beforeEach, describe, expect, it, vi } from "vitest"
import ChatPage from "../chat-page"

const fixture = vi.hoisted(() => ({ api: {
  agents: vi.fn(), chatLLMProfiles: vi.fn(), conversations: vi.fn(), mainSessions: vi.fn(),
  conversationHistory: vi.fn(), conversationMessages: vi.fn(),
} }))
vi.mock("@/services/chat-workspace.service", () => ({ chatWorkspaceAPI: fixture.api, CODE_AUDIT_AGENT: "mainagent", INTRANET_AGENT: "internal_pentest", FIRMWARE_AGENT: "firmware_audit" }))
vi.mock("@/components/ai/conversation-files", () => ({ ConversationFiles: ({ scope, scopeId }: { scope: string; scopeId: string }) => <div data-testid="file-scope">{scope}:{scopeId}</div> }))
vi.mock("@/hooks/artex/use-side-questions", () => ({ useSideQuestions: () => ({ handleCommand: () => false }) }))
vi.mock("../side-question-workspace", () => ({ SideQuestionButton: () => null, SideQuestionWorkspace: ({ children }: { children: React.ReactNode }) => children }))
vi.mock("../approval-execution-focus", () => ({ ApprovalExecutionFocus: () => null, useApprovalFocus: () => ({ state: null }), useApprovalHistory: () => ({ ready: true }) }))

describe("file scope in each conversation mode", () => {
  beforeEach(() => {
    vi.resetAllMocks()
    localStorage.clear()
    window.history.replaceState(null, "", "/ai/chat/")
    fixture.api.agents.mockResolvedValue([])
    fixture.api.chatLLMProfiles.mockResolvedValue([])
    fixture.api.mainSessions.mockResolvedValue({ sessions: [{ seq: 0 }, { seq: 2 }], current: 2 })
    fixture.api.conversationHistory.mockResolvedValue({ items: [], cursor: 0, running: false, hasMore: false })
    fixture.api.conversationMessages.mockResolvedValue({ items: [], cursor: 0, running: false })
  })

  it.each([
    ["auto", "11111111-1111-4111-8111-111111111111", "session:11111111-1111-4111-8111-111111111111"],
    ["custom-agent", "22222222-2222-4222-8222-222222222222", "session:22222222-2222-4222-8222-222222222222"],
    ["mainagent", "42", "task:42"],
    ["internal_pentest", "intranet:43", "task:43"],
    ["firmware_audit", "firmware:44", "task:44"],
  ])("routes %s files to its authorized workspace", async (agentKey, id, expected) => {
    fixture.api.conversations.mockResolvedValue([{ id, title: "文件下载测试", agent_key: agentKey, running: false, created_at: "2026-12-10T00:00:00Z", updated_at: "2026-12-10T00:00:00Z" }])
    render(<ChatPage />)
    fireEvent.click(await screen.findByText("文件下载测试"))
    expect(await screen.findByTestId("file-scope")).toHaveTextContent(expected)
  })
})
