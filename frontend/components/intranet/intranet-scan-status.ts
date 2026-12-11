import type { IntranetScan } from "@/types/intranet.types"

export function scanEvidenceMessage(scan: IntranetScan): string {
  switch (scan.status) {
    case "queued": return "任务仍在排队，尚未开始扫描，因此还没有证据。可停止排队等待。"
    case "running": return "扫描正在执行，观测结果会在扫描结束后保存。当前尚无已保存证据，不代表没有发现资产。"
    case "cancelling": return "已请求停止，正在等待执行器退出。已保存的证据会保留。"
    case "cancelled": return "扫描已取消，本次没有已保存的观测证据。"
    case "failed": return "扫描失败且没有已保存的观测证据，请查看上方的失败原因。"
    case "partial": return "扫描未完整结束，当前没有可展示的已保存证据，请查看上方的诊断信息。"
    default: return "扫描已完成，本次没有发现可保存的观测结果。"
  }
}
