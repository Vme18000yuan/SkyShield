import { fireEvent, render, screen, waitFor, within } from "@testing-library/react"
import { beforeEach, expect, it, vi } from "vitest"
import type { IntranetProject as Project, IntranetScan } from "@/types/intranet.types"
import { IntranetProject } from "../intranet-project"
import { IntranetScans } from "../intranet-records"

const actions = vi.hoisted(() => ({ stop: vi.fn(), cancel: vi.fn(), remove: vi.fn(), start: vi.fn(), push: vi.fn() }))
let project: Project
let scan: IntranetScan
vi.mock("next/navigation", () => ({ useRouter: () => ({ push: actions.push }) }))
vi.mock("@/hooks/use-intranet", () => ({
  useIntranetProject: () => ({ data: project }),
  useIntranetCapabilities: () => ({ data: { fscan: { ready: true } } }),
  useIntranetMutations: () => ({
    scan: { mutateAsync: actions.start, isPending: false },
    remove: { mutateAsync: actions.remove, isPending: false },
    cancelScans: { mutateAsync: actions.stop, isPending: false },
    cancel: { mutateAsync: actions.cancel, isPending: false },
  }),
  useIntranetCollection: (_id: string, kind: string) => ({ data: { items: kind === "scans" ? [scan] : [], totalSize: kind === "scans" ? 1 : 0 } }),
  useIntranetScan: () => ({ data: scan }),
  useIntranetRuns: () => ({ data: { runs: [] } }),
}))
vi.mock("@/components/common/page-header", () => ({ PageHeader: ({ title, descriptionAction }: { title: string; descriptionAction: React.ReactNode }) => <header><h1>{title}</h1>{descriptionAction}</header> }))
vi.mock("../intranet-overview", () => ({ IntranetOverview: () => <div>项目概况</div> }))
vi.mock("../intranet-assets", () => ({ IntranetAssets: () => <div>资产</div> }))
vi.mock("@/components/settings/ai/artex-markdown", () => ({ Markdown: () => null }))

beforeEach(() => {
  for (const action of Object.values(actions)) action.mockReset()
  actions.stop.mockResolvedValue({ requestedCount: 2 })
  project = {
    id: "11111111-1111-4111-8111-111111111111", displayName: "测试内网", organizationId: 1,
    organizationName: "测试组织", description: "", assetId: "1", cidrs: ["192.0.2.1/32"], ports: [80],
    canEditScope: true,
    activeScanCount: 2, hostCount: 0, serviceCount: 0, findingCount: 0, createdAt: "2026-12-10T00:00:00Z",
  }
  scan = {
    id: "33333333-3333-4333-8333-333333333333", projectId: project.id, requestId: "44444444-4444-4444-8444-444444444444",
    mode: "discovery", status: "queued", targets: ["192.0.2.1"], ports: [80], phase: "等待执行",
    observationCount: 0, findingCount: 0, engineVersion: "fixture", diagnostic: "",
    createdAt: "2026-12-10T00:00:00Z", startedAt: null, finishedAt: null,
  }
})

it("offers project-wide stop beside start and prevents duplicate queueing", async () => {
  render(<IntranetProject id={project.id} />)
  expect(screen.getByRole("button", { name: "开始测绘" })).toBeDisabled()
  expect(screen.getByText(/本项目有 2 个扫描尚未结束/)).toBeInTheDocument()
  fireEvent.click(screen.getByRole("button", { name: "停止测绘" }))
  await waitFor(() => expect(actions.stop).toHaveBeenCalledExactlyOnceWith(project.id))
  expect(actions.start).not.toHaveBeenCalled()
  expect(actions.remove).not.toHaveBeenCalled()
  expect(screen.getByRole("button", { name: "开始测绘" })).toBeDisabled()
})

it("lets the deletion dialog stop scans and waits for acknowledged completion", async () => {
  const view = render(<IntranetProject id={project.id} />)
  fireEvent.click(screen.getByRole("button", { name: "删除项目" }))
  const dialog = within(screen.getByRole("dialog"))
  fireEvent.change(dialog.getByRole("textbox", { name: "确认删除的内网项目名称" }), { target: { value: project.displayName } })
  expect(dialog.getByRole("button", { name: "确认删除" })).toBeDisabled()
  fireEvent.click(dialog.getByRole("button", { name: "停止项目测绘" }))
  await waitFor(() => expect(actions.stop).toHaveBeenCalledOnce())
  expect(dialog.getByRole("button", { name: "确认删除" })).toBeDisabled()
  project = { ...project, activeScanCount: 0 }
  view.rerender(<IntranetProject id={project.id} />)
  expect(dialog.getByRole("button", { name: "确认删除" })).toBeEnabled()
  expect(actions.remove).not.toHaveBeenCalled()
})

it("explains queued evidence and refreshes an open dialog through running and failed states", async () => {
  const view = render(<IntranetScans id={project.id} />)
  fireEvent.click(screen.getByRole("button", { name: "查看证据" }))
  const dialog = within(screen.getByRole("dialog"))
  expect(dialog.getByText(/任务仍在排队，尚未开始扫描/)).toBeInTheDocument()
  scan = { ...scan, status: "running", phase: "执行中", startedAt: "2026-12-10T00:01:00Z" }
  view.rerender(<IntranetScans id={project.id} />)
  expect(dialog.getByText(/当前尚无已保存证据，不代表没有发现资产/)).toBeInTheDocument()
  expect(dialog.queryByText(/任务仍在排队/)).not.toBeInTheDocument()
  scan = { ...scan, status: "failed", phase: "执行中断", diagnostic: "执行进程中断或租约失效" }
  view.rerender(<IntranetScans id={project.id} />)
  expect(dialog.getByText(scan.diagnostic)).toBeInTheDocument()
  expect(dialog.getByText(/扫描失败且没有已保存的观测证据/)).toBeInTheDocument()
})

it.each([
  ["queued", "取消排队"], ["running", "停止"], ["cancelling", "重试停止"],
] as const)("keeps a stop action for %s scans", async (status, label) => {
  scan = { ...scan, status }
  render(<IntranetScans id={project.id} />)
  fireEvent.click(screen.getByRole("button", { name: label }))
  await waitFor(() => expect(actions.cancel).toHaveBeenCalledExactlyOnceWith({ id: project.id, scan: scan.id }))
})

it("shows a stop failure instead of declaring the project idle", async () => {
  actions.stop.mockRejectedValue(new Error("停止请求失败"))
  render(<IntranetProject id={project.id} />)
  fireEvent.click(screen.getByRole("button", { name: "停止测绘" }))
  expect(await screen.findByRole("alert")).toHaveTextContent("停止请求失败")
  expect(screen.getByRole("button", { name: "开始测绘" })).toBeDisabled()
})


it("opens the overview for a retired directory tab and retains network controls", () => {
  render(<IntranetProject id={project.id} initialTab="directory" />)
  expect(screen.queryByRole("tab", { name: "BloodHound" })).not.toBeInTheDocument()
  expect(screen.getByRole("tab", { name: "概况" })).toHaveAttribute("aria-selected", "true")
  expect(screen.getByRole("button", { name: "开始测绘" })).toBeInTheDocument()
})

it("keeps retired directory scans readable without offering synchronization", () => {
  scan = { ...scan, mode: "bloodhound", status: "cancelled", diagnostic: "BloodHound 集成已停用，历史数据保留。" }
  render(<IntranetScans id={project.id} />)
  expect(screen.getByText("域分析（已停用）")).toBeInTheDocument()
  expect(screen.queryByRole("button", { name: "查看域图" })).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole("button", { name: "查看证据" }))
  expect(within(screen.getByRole("dialog")).getByText(scan.diagnostic)).toBeInTheDocument()
})
