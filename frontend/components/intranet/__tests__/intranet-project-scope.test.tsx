import { fireEvent, render, screen, waitFor, within } from "@testing-library/react"
import { beforeEach, expect, it, vi } from "vitest"
import type { IntranetProject, IntranetScopeUpdate } from "@/types/intranet.types"
import { IntranetProjects } from "../intranet-projects"
import { formatProjectPorts, parseProjectPorts } from "../intranet-project-ports"

const { save, create, push } = vi.hoisted(() => ({ save: vi.fn(), create: vi.fn(), push: vi.fn() }))
let project: IntranetProject
vi.mock("next/navigation", () => ({ useRouter: () => ({ push }) }))
vi.mock("@/hooks/use-intranet", () => ({
  useIntranetProjects: () => ({ data: { projects: [project], totalSize: 1 } }),
  useIntranetMutations: () => ({ create: { mutateAsync: create, isPending: false } }),
  useUpdateIntranetScope: () => ({ mutateAsync: save, isPending: false }),
}))
vi.mock("../intranet-selectors", () => ({ IntranetOrganizationSelect: ({ all, onChange }: { all?: boolean; onChange: (id: number) => void }) =>
  all ? null : <button type="button" onClick={() => onChange(1)}>测试组织</button> }))

beforeEach(() => {
  save.mockReset()
  create.mockReset()
  push.mockReset()
  project = {
    id: "11111111-1111-4111-8111-111111111111", displayName: "内网项目", description: "", organizationId: 1,
    organizationName: "测试组织", assetId: "5", cidrs: ["192.0.2.1/32", "192.0.2.4/30"], ports: [80, 443],
    canEditScope: true, hostCount: 0, serviceCount: 0, findingCount: 0, createdAt: "",
  }
})

function openScope() {
  fireEvent.click(screen.getByRole("button", { name: "查看资产" }))
  return within(screen.getByRole("dialog"))
}

it("opens the configured scope before any discovery and saves edits, additions and removals", async () => {
  const previous = { cidrs: project.cidrs, ports: project.ports }
  const previousSettings = { description: "" }
  save.mockImplementation(async ({ input }: { input: IntranetScopeUpdate }) => {
    project = { ...project, ...input.settings, cidrs: input.targetInputs ?? input.cidrs, targetInputs: input.targetInputs, ports: input.ports }
    return project
  })
  render(<IntranetProjects />)
  const dialog = openScope()
  expect(dialog.getByLabelText("targets")).toHaveValue("192.0.2.1/32\n192.0.2.4/30")
  fireEvent.change(dialog.getByLabelText("targets"), { target: { value: "192.0.2.8/30\r\n \r\n 192.0.2.20/32\n192.0.2.20/32\n" } })
  fireEvent.change(dialog.getByDisplayValue("80, 443"), { target: { value: "443，8443-8445，8444" } })
  fireEvent.change(dialog.getByLabelText("notes"), { target: { value: "窗口备注" } })
  const settings = { description: "窗口备注" }
  fireEvent.click(dialog.getByRole("button", { name: "save" }))
  await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument())
  expect(save).toHaveBeenCalledExactlyOnceWith({
    id: project.id, input: { cidrs: previous.cidrs, targetInputs: ["192.0.2.8/30", "192.0.2.20/32"], previousTargetInputs: previous.cidrs, ports: [443, 8443, 8444, 8445], previous, settings, previousSettings },
  })
  const reopened = openScope()
  expect(reopened.getByLabelText("targets")).toHaveValue("192.0.2.8/30\n192.0.2.20/32")
  expect(reopened.getByDisplayValue("443, 8443-8445")).toBeInTheDocument()
  expect(reopened.getByDisplayValue("窗口备注")).toBeInTheDocument()

})

it("keeps the draft and its original scope across a refetch and a rejected save", async () => {
  const previous = { cidrs: project.cidrs, ports: project.ports }
  save.mockRejectedValue(new Error("项目扫描范围已更改"))
  const view = render(<IntranetProjects />)
  const dialog = openScope()
  fireEvent.change(dialog.getByLabelText("targets"), { target: { value: "192.0.2.18\nserver.example.internal" } })
  fireEvent.change(dialog.getByDisplayValue("80, 443"), { target: { value: "8080" } })
  project = { ...project, ports: [8443], description: "远端备注", targetInputs: ["updated.example.internal"] }
  view.rerender(<IntranetProjects />)
  fireEvent.click(dialog.getByRole("button", { name: "save" }))
  expect(await dialog.findByRole("alert")).toHaveTextContent("项目扫描范围已更改")
  expect(dialog.getByDisplayValue("8080")).toBeInTheDocument()
  expect(dialog.getByLabelText("targets")).toHaveValue("192.0.2.18\nserver.example.internal")
  expect(save.mock.calls[0][0].input.previous).toEqual(previous)
  expect(save.mock.calls[0][0].input.previousTargetInputs).toEqual(previous.cidrs)
  expect(save.mock.calls[0][0].input.previousSettings.description).toBe("")
  fireEvent.click(dialog.getByRole("button", { name: "cancel" }))
  const reopened = openScope()
  expect(reopened.getByDisplayValue("8443")).toBeInTheDocument()
  expect(reopened.getByLabelText("targets")).toHaveValue("updated.example.internal")
})

it("shows the persisted values without editing controls for a read-only owner", () => {
  project = { ...project, canEditScope: false }
  render(<IntranetProjects />)
  const dialog = openScope()
  expect(dialog.getByLabelText("targets")).toHaveAttribute("readonly")
  expect(dialog.getByLabelText("targets")).toHaveValue("192.0.2.1/32\n192.0.2.4/30")
  expect(dialog.getByLabelText("notes")).toHaveAttribute("readonly")
  expect(dialog.queryByRole("combobox", { name: "connection" })).not.toBeInTheDocument()
  expect(dialog.queryByRole("button", { name: "save" })).not.toBeInTheDocument()
})

it("creates a project from pasted targets and rejects invalid port intervals before saving", async () => {
  create.mockResolvedValue(project)
  render(<IntranetProjects />)
  fireEvent.click(screen.getByRole("button", { name: "创建项目" }))
  const dialog = within(screen.getByRole("dialog"))
  fireEvent.change(dialog.getByLabelText("name"), { target: { value: "新项目" } })
  fireEvent.click(dialog.getByRole("button", { name: "测试组织" }))
  fireEvent.change(dialog.getByLabelText("targets"), { target: { value: "192.0.2.1\r\n\r\n192.0.2.2\nserver.example.internal\n192.0.2.1" } })
  fireEvent.change(dialog.getByLabelText("ports"), { target: { value: "8445-8443" } })
  fireEvent.click(dialog.getByRole("button", { name: "create" }))
  expect(await dialog.findByRole("alert")).toHaveTextContent("invalidPorts")
  expect(create).not.toHaveBeenCalled()
  fireEvent.change(dialog.getByLabelText("ports"), { target: { value: "1-65535, 80, 8443" } })
  fireEvent.click(dialog.getByRole("button", { name: "create" }))
  await waitFor(() => expect(push).toHaveBeenCalledWith(`/internal-pentest/projects/${project.id}/`))
  const expectedPorts = Array.from({ length: 65535 }, (_, index) => index + 1)
  expect(create).toHaveBeenCalledWith({ cidrs: [], targetInputs: ["192.0.2.1", "192.0.2.2", "server.example.internal"], ports: expectedPorts, displayName: "新项目", organizationId: 1, description: "" })
})

it("submits a pasted target list beyond the former project limits", async () => {
  create.mockResolvedValue(project)
  render(<IntranetProjects />)
  fireEvent.click(screen.getByRole("button", { name: "创建项目" }))
  const dialog = within(screen.getByRole("dialog"))
  fireEvent.change(dialog.getByLabelText("name"), { target: { value: "批量目标" } })
  fireEvent.click(dialog.getByRole("button", { name: "测试组织" }))
  const targets = Array.from({ length: 5000 }, (_, i) => `198.18.${Math.floor(i / 256)}.${i % 256}`)
  fireEvent.change(dialog.getByLabelText("targets"), { target: { value: targets.join("\n") } })
  fireEvent.click(dialog.getByRole("button", { name: "create" }))
  await waitFor(() => expect(create).toHaveBeenCalledOnce())
  expect(create.mock.calls[0][0].targetInputs).toEqual(targets)
})

it("does not expose retired directory configuration on either project form", () => {
  render(<IntranetProjects />)
  expect(screen.queryByText(/BloodHound/)).not.toBeInTheDocument()
  const dialog = openScope()
  expect(dialog.queryByLabelText("domainSid")).not.toBeInTheDocument()
  expect(dialog.queryByRole("combobox", { name: "connection" })).not.toBeInTheDocument()
  fireEvent.click(dialog.getByRole("button", { name: "cancel" }))
  fireEvent.click(screen.getByRole("button", { name: "创建项目" }))
  expect(screen.queryByLabelText("domainSid")).not.toBeInTheDocument()
  expect(screen.queryByRole("combobox", { name: "connection" })).not.toBeInTheDocument()
})

it("round trips ranges of any size, including overlaps and the complete TCP port space", () => {
  const ports = parseProjectPorts("65535，1 – 255; 8000-10000; 8080,8443,9200")
  expect(ports).toHaveLength(2257)
  expect(formatProjectPorts(ports!)).toBe("1-255, 8000-10000, 65535")
  expect(parseProjectPorts(formatProjectPorts(ports!))).toEqual(ports)
  const allPorts = parseProjectPorts("1-65535, 80, 8000-10000, 65535")
  expect(allPorts).toEqual(Array.from({ length: 65535 }, (_, index) => index + 1))
  expect(formatProjectPorts(allPorts!)).toBe("1-65535")
  expect(parseProjectPorts("1-2258")).toHaveLength(2258)
  expect(parseProjectPorts("1-256,8000-10000,65535")).toHaveLength(2258)
  expect(parseProjectPorts("")).toEqual([])
  for (const invalid of ["0", "65536", "0-65535", "1-65536", "2-1", "-1", "1-2-3", "tcp", ",；", "1.5"]) {
    expect(parseProjectPorts(invalid)).toBeNull()
  }
})
