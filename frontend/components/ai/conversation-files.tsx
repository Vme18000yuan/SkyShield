"use client"

import * as React from "react"
import { useQuery } from "@tanstack/react-query"
import { useLocale, useTranslations } from "next-intl"
import { toast } from "sonner"
import { ArrowLeft, FileText } from "@/components/icons"
import { semanticIcons } from "@/components/icons/semantic-icons"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { useAuth } from "@/hooks/use-auth"
import { getErrorMessage } from "@/lib/api-client"
import { saveBlobAsFile } from "@/lib/file-save-utils"
import { textRole } from "@/lib/typography"
import { formatBytes } from "@/lib/utils"
import { conversationFilesService, type ConversationFile, type WorkspaceFileScope } from "@/services/conversation-files.service"

type FileScope = { scope: WorkspaceFileScope; scopeId: string; running: boolean }
const Folder = semanticIcons.concept.directory
const Download = semanticIcons.action.download
const Refresh = semanticIcons.action.refresh

export function ConversationFiles(props: FileScope) {
  const t = useTranslations("aiChat.files")
  const [open, setOpen] = React.useState(false)
  return <Dialog open={open} onOpenChange={setOpen}>
    <DialogTrigger render={<Button variant="outline" size="sm" />}><Folder className="size-4" />{t("title")}</DialogTrigger>
    <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-3xl">
      <DialogHeader>
        <DialogTitle>{t("title")}</DialogTitle>
        <DialogDescription>{t(props.scope === "task" ? "taskDescription" : "description")}</DialogDescription>
      </DialogHeader>
      {open && <ConversationFileBrowser key={`${props.scope}:${props.scopeId}`} {...props} />}
    </DialogContent>
  </Dialog>
}

function ConversationFileBrowser({ scope, scopeId, running }: FileScope) {
  const t = useTranslations("aiChat.files")
  const locale = useLocale()
  const user = useAuth().data?.user?.id
  const [directory, setDirectory] = React.useState("")
  const [cursors, setCursors] = React.useState([0])
  const [downloading, setDownloading] = React.useState<string | null>(null)
  const downloadController = React.useRef<AbortController | null>(null)
  React.useEffect(() => () => downloadController.current?.abort(), [])
  const cursor = cursors[cursors.length - 1]
  const query = useQuery({
    queryKey: ["conversation-files", user, scope, scopeId, directory, cursor, running],
    queryFn: ({ signal }) => conversationFilesService.list(scope, scopeId, directory, cursor, signal),
    enabled: Boolean(user),
    gcTime: 0,
    retry: false,
    refetchInterval: running ? 5000 : false,
  })
  const navigate = (path: string) => { setDirectory(path); setCursors([0]) }
  const download = async (file: ConversationFile) => {
    const controller = new AbortController()
    downloadController.current = controller
    setDownloading(file.path)
    try {
      const blob = await conversationFilesService.download(scope, scopeId, file.path, controller.signal)
      if (!controller.signal.aborted) saveBlobAsFile(blob, file.displayName)
    } catch (error) {
      if (!controller.signal.aborted) toast.error(t("downloadFailed"), { description: getErrorMessage(error) })
    } finally {
      if (!controller.signal.aborted) setDownloading(null)
      if (downloadController.current === controller) downloadController.current = null
    }
  }
  return <div className="space-y-4">
    <div className="flex flex-wrap items-center gap-2">
      <Button variant="outline" size="sm" disabled={!directory} onClick={() => navigate(directory.split("/").slice(0, -1).join("/"))}><ArrowLeft className="size-4" />{t("parent")}</Button>
      <Button variant="ghost" size="sm" onClick={() => navigate("")}>{t("root")}</Button>
      <span className={`${textRole.code} min-w-0 flex-1 break-all`}>{directory || "/"}</span>
      <Button variant="outline" size="sm" disabled={query.isFetching} onClick={() => void query.refetch()}><Refresh className="size-4" />{t("refresh")}</Button>
    </div>
    {running && <p className={textRole.helperText}>{t("running")}</p>}
    {query.isPending ? <p role="status" className={textRole.helperText}>{t("loading")}</p> : query.isError ?
      <p role="alert" className={textRole.helperText}>{t("loadFailed")} {getErrorMessage(query.error)}</p> : <>
      <div className="max-h-96 overflow-auto">
        <Table>
          <TableHeader><TableRow>
            <TableHead>{t("name")}</TableHead><TableHead>{t("size")}</TableHead><TableHead>{t("modified")}</TableHead><TableHead>{t("actions")}</TableHead>
          </TableRow></TableHeader>
          <TableBody>
            {query.data.items.map(file => <TableRow key={file.path}>
              <TableCell>{file.kind === "directory" ?
                <Button variant="ghost" size="sm" onClick={() => navigate(file.path)} title={file.path}><Folder className="size-4 shrink-0" /><span className="break-all">{file.displayName}</span></Button> :
                <span className="flex items-center gap-2"><FileText className="size-4 shrink-0" /><span className={`${textRole.tableCellPrimary} break-all`}>{file.displayName}</span></span>}
              </TableCell>
              <TableCell className={textRole.tableCellSecondary}>{file.kind === "file" ? formatBytes(file.size) : "—"}</TableCell>
              <TableCell className={textRole.tableCellSecondary}>{new Date(file.modifiedAt).toLocaleString(locale)}</TableCell>
              <TableCell>{file.kind === "file" && <Button variant="outline" size="sm" disabled={downloading !== null} aria-label={t("downloadFile", { name: file.displayName })} onClick={() => void download(file)}><Download className="size-4" />{downloading === file.path ? t("downloading") : t("download")}</Button>}</TableCell>
            </TableRow>)}
            {!query.data.items.length && <TableRow><TableCell colSpan={4}><p className={textRole.helperText}>{t("empty")}</p></TableCell></TableRow>}
          </TableBody>
        </Table>
      </div>
      <div className="flex items-center justify-end gap-2">
        <Button variant="outline" size="sm" disabled={cursors.length === 1} onClick={() => setCursors(current => current.slice(0, -1))}>{t("previous")}</Button>
        <Button variant="outline" size="sm" disabled={query.data.nextCursor === undefined} onClick={() => { const next = query.data.nextCursor; if (next !== undefined) setCursors(current => [...current, next]) }}>{t("next")}</Button>
      </div>
    </>}
  </div>
}
