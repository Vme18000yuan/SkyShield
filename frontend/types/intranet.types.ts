export interface IntranetProject {
  id: string; displayName: string; description: string
  organizationId: number; organizationName: string; assetId: string
  cidrs: string[]; targetInputs?: string[]; ports: number[]; canEditScope?: boolean
  hostCount: number; serviceCount: number; findingCount: number; createdAt: string
  activeScanCount?: number
}
export interface IntranetProjectInput {
  displayName: string; description: string; organizationId: number
  cidrs: string[]; targetInputs?: string[]; ports: number[]
}
export type IntranetProjectScope = Pick<IntranetProject, "cidrs" | "ports">
export type IntranetProjectSettings = Pick<IntranetProject, "description">
export type IntranetScopeUpdate = IntranetProjectScope & {
  previous: IntranetProjectScope
  targetInputs?: string[]
  previousTargetInputs?: string[]
  settings?: IntranetProjectSettings
  previousSettings?: IntranetProjectSettings
}
export interface IntranetOverview {
  projectCount: number; hostCount: number; serviceCount: number; findingCount: number
  critical: number; high: number; medium: number; low: number; info: number; unknown: number
  typeCount: number; types: { vulnclass: string; count: number }[]
  runningScans: number; completedScans: number; failedScans: number
}
export interface IntranetCapability { ready: boolean; version: string; message: string; features?: string[] }
export interface IntranetCapabilities { fscan: IntranetCapability; impacket?: IntranetCapability; netexec?: IntranetCapability; executor: string }
export type IntranetScanMode = "discovery" | "assessment"
export interface IntranetScanOptions {
  inventoryTool?: "impacket" | "netexec"; inventoryPort?: number
  services?: string[]; bruteForce?: boolean; webPoc?: boolean; pocFilter?: string
  redisExploit?: { writePath: string; writeContent: string }; reason?: string
}
export interface IntranetScan {
  id: string; projectId: string; taskId?: string; requestId: string; mode: IntranetScanMode | "bloodhound" // Historical records only.
  targets: string[]; ports: number[]; status: "queued" | "running" | "cancelling" | "cancelled" | "succeeded" | "partial" | "failed"
  phase: string; engineVersion: string; diagnostic: string; observationCount: number; findingCount: number
  inputFilename?: string; createdAt: string; startedAt: string | null; finishedAt: string | null
  options?: IntranetScanOptions
}
export interface IntranetScanInput { requestId: string; mode: IntranetScanMode; targets?: string[]; ports?: number[]; options?: IntranetScanOptions }
export interface IntranetHost { id: string; ip: string; assetId: string; hostname: string; operatingSystem: string; serviceCount: number; lastSeenAt: string }
export interface IntranetService { id: string; ip: string; port: number; protocol: string; assetId: string; serviceName: string; version: string; banner: string; observationId: string; lastSeenAt: string }
export interface IntranetFinding { id: string; displayName: string; severity: string; vulnclass: string; summary: string; recommendation: string; source: string; observationId: string; vulnerabilityId: number | null; createdAt: string }
export interface IntranetObservation { id: string; scanId: string; ip: string; port: number; kind: string; status: string; details: Record<string, unknown>; observedAt: string }
export interface IntranetRun { id: string; projectId: string; taskId: string; status: string; goal: string; report: string; createdAt: string }
export interface IntranetGraph {
  inventorySource?: { scanId: string; finishedAt: string }
  nodes: { id: string; label: string; kind: string; details?: Record<string, unknown> }[]
  edges: { id: string; source: string; target: string; kind: string; label: string }[]
  truncated: boolean; observedAt: string
}
export interface IntranetCollections { hosts: IntranetHost; services: IntranetService; findings: IntranetFinding; observations: IntranetObservation; scans: IntranetScan }
