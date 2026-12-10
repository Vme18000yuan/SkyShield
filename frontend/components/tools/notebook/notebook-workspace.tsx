"use client"

import * as React from "react"
import { useTranslations } from "next-intl"
import { useAuth } from "@/hooks/use-auth"
import { useToolWorkspace } from "@/hooks/use-tool-workspace"
import { semanticIcons } from "@/components/icons/semantic-icons"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { AlertDialog, AlertDialogClose, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle, AlertDialogTrigger } from "@/components/ui/alert-dialog"
import { CodeEditor } from "@/components/shared/editors/code-editor"
import { CopyButton } from "@/components/shared/feedback/copy-button"
import { WorkspaceSaveStatus } from "@/components/tools/workspace-save-status"
import { MarkdownPreview } from "./markdown-preview"
import { textRole } from "@/lib/typography"
import { newRequestId } from "@/lib/request-id"
import type { NotebookDocument, NotebookNote } from "@/lib/tool-workspace-documents"

const Add = semanticIcons.action.add
const Delete = semanticIcons.action.delete

export function NotebookWorkspace() {
  const user = useAuth().data?.user?.id
  return user ? <PersonalNotebook key={user} user={user} /> : null
}

function PersonalNotebook({ user }: { user: number }) {
  const t = useTranslations("notebook")
  const workspace = useToolWorkspace(user, "notebook")
  const document = workspace.document as NotebookDocument
  const note = document.notes.find(item => item.id === document.activeId)
  const [preview, setPreview] = React.useState(false)
  const change = (update: (current: NotebookDocument) => NotebookDocument) => workspace.store.update(update(workspace.store.getSnapshot().document as NotebookDocument))
  const edit = (patch: Partial<NotebookNote>) => {
    if (!note) return
    change(current => ({ ...current, notes: current.notes.map(item => item.id === note.id ? { ...item, ...patch, updatedAt: new Date().toISOString() } : item) }))
  }
  const add = () => {
    const item: NotebookNote = { id: newRequestId(), title: t("untitled"), markdown: "", updatedAt: new Date().toISOString() }
    change(current => ({ ...current, notes: [...current.notes, item], activeId: item.id }))
    setPreview(false)
  }
  const remove = (id: string) => change(current => {
    const notes = current.notes.filter(item => item.id !== id)
    return { ...current, notes, activeId: current.activeId === id ? notes[0]?.id ?? null : current.activeId }
  })

  return <div className="space-y-3">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <WorkspaceSaveStatus state={workspace} store={workspace.store} />
      <Button size="sm" disabled={!workspace.ready} onClick={add}><Add className="size-4" />{t("newNote")}</Button>
    </div>
    {workspace.ready && <div className="grid min-w-0 gap-3 lg:grid-cols-4">
      <nav aria-label={t("notes")} className="max-h-128 space-y-1 overflow-y-auto rounded-lg border bg-card p-2">
        {document.notes.map(item => <Button key={item.id} variant={item.id === document.activeId ? "secondary" : "ghost"} layout="fullWidth" className="justify-start" onClick={() => change(current => ({ ...current, activeId: item.id }))} aria-pressed={item.id === document.activeId} title={item.title || t("untitled")}><span className="truncate">{item.title || t("untitled")}</span></Button>)}
        {!document.notes.length && <p className={`${textRole.helperText} p-2`}>{t("empty")}</p>}
      </nav>
      {note ? <section aria-label={t("content")} className="min-w-0 space-y-3 rounded-lg border bg-card p-3 lg:col-span-3">
        <div className="flex flex-wrap items-center gap-2">
          <Input aria-label={t("noteTitle")} value={note.title} placeholder={t("untitled")} maxLength={200} className="min-w-0 flex-1" onChange={event => edit({ title: event.target.value })} />
          <CopyButton value={note.markdown} copyLabel={t("copy")} copiedLabel={t("copied")} copyFailedLabel={t("copyFailed")} />
          <AlertDialog><AlertDialogTrigger render={<Button size="sm" variant="outline" />}><Delete className="size-4" />{t("delete")}</AlertDialogTrigger>
            <AlertDialogContent><AlertDialogHeader><AlertDialogTitle>{t("deleteTitle", { title: note.title || t("untitled") })}</AlertDialogTitle><AlertDialogDescription>{t("deleteDescription")}</AlertDialogDescription></AlertDialogHeader>
              <AlertDialogFooter><AlertDialogClose variant="outline">{t("cancel")}</AlertDialogClose><AlertDialogClose variant="destructive" onClick={() => remove(note.id)}>{t("delete")}</AlertDialogClose></AlertDialogFooter>
            </AlertDialogContent>
          </AlertDialog>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant={!preview ? "secondary" : "outline"} aria-pressed={!preview} onClick={() => setPreview(false)}>{t("edit")}</Button>
          <Button size="sm" variant={preview ? "secondary" : "outline"} aria-pressed={preview} onClick={() => setPreview(true)}>{t("preview")}</Button>
          <p className={textRole.helperText}>{t("syntaxHint")}</p>
        </div>
        {preview ? <div className="min-h-80 overflow-auto rounded-md border p-4"><MarkdownPreview markdown={note.markdown} /></div> :
          <CodeEditor key={`${note.id}:${workspace.reset}`} value={note.markdown} onChange={markdown => edit({ markdown })} language="plaintext" placeholder={t("placeholder")} showFoldGutter={false} className="h-112" />}
      </section> : <p className={`${textRole.helperText} rounded-lg border p-4 lg:col-span-3`}>{t("start")}</p>}
    </div>}
  </div>
}
