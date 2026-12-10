"use client"

import { useTranslations } from "next-intl"
import { Button } from "@/components/ui/button"
import { AlertDialog, AlertDialogClose, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle, AlertDialogTrigger } from "@/components/ui/alert-dialog"
import { textRole } from "@/lib/typography"
import type { WorkspaceState, ToolWorkspaceStore } from "@/lib/tool-workspace-store"

export function WorkspaceSaveStatus({ state, store }: { state: WorkspaceState; store: ToolWorkspaceStore }) {
  const t = useTranslations("toolWorkspace")
  return <div className="flex flex-wrap items-center gap-2">
    <p role={state.error || state.recoveryFailed && state.dirty ? "alert" : "status"} className={textRole.helperText}>
      {state.error ? t(`errors.${state.error}`) : !state.ready ? t("loading") : state.saving || state.dirty ? t("saving") : t("saved")}
      {state.recoveryFailed && state.dirty && <> {t("recoveryFailed")}</>}
    </p>
    {state.error && state.error !== "conflict" && <Button size="sm" variant="outline" onClick={() => void store.retry()}>{t("retry")}</Button>}
    {state.error === "conflict" && <>
      <Button size="sm" variant="outline" onClick={() => void store.resolve(true)}>{t("keepLocal")}</Button>
      <AlertDialog><AlertDialogTrigger render={<Button size="sm" variant="outline" />}>{t("useServer")}</AlertDialogTrigger>
        <AlertDialogContent><AlertDialogHeader><AlertDialogTitle>{t("replaceTitle")}</AlertDialogTitle><AlertDialogDescription>{t("replaceDescription")}</AlertDialogDescription></AlertDialogHeader>
          <AlertDialogFooter><AlertDialogClose variant="outline">{t("cancel")}</AlertDialogClose><AlertDialogClose onClick={() => void store.resolve(false)}>{t("useServer")}</AlertDialogClose></AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>}
  </div>
}
