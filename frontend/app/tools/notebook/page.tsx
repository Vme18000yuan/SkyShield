import { getTranslations } from "next-intl/server"
import { PageHeader } from "@/components/common/page-header"
import { COMPACT_CONTENT_GUTTER_CLASS, COMPACT_PAGE_SHELL_CLASS } from "@/components/shared/layout/page-shell-density"
import { NotebookWorkspace } from "@/components/tools/notebook/notebook-workspace"

export default async function NotebookPage() {
  const t = await getTranslations("notebook")
  return <div className={COMPACT_PAGE_SHELL_CLASS}><PageHeader code="TOOLS-06" title={t("title")} description={t("description")} /><div className={COMPACT_CONTENT_GUTTER_CLASS}><NotebookWorkspace /></div></div>
}
