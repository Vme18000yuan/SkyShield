"use client"

import { useState, type FormEvent } from "react"
import { useRouter } from "next/navigation"
import { useTranslations } from "next-intl"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Textarea } from "@/components/ui/textarea"
import { useIntranetMutations, useUpdateIntranetScope } from "@/hooks/use-intranet"
import { getErrorMessage } from "@/lib/api-client"
import type { IntranetProject } from "@/types/intranet.types"
import { formatProjectPorts, parseProjectPorts } from "./intranet-project-ports"
import { IntranetOrganizationSelect } from "./intranet-selectors"

export function IntranetProjectDialog({ project, onClose }: { project?: IntranetProject; onClose: () => void }) {
  const t = useTranslations("intranet.scope")
  const actions = useTranslations("common.actions")
  const router = useRouter()
  const { create } = useIntranetMutations()
  const update = useUpdateIntranetScope()
  // A list refetch can change project mid-edit. Compare against the values the user opened.
  const [previous] = useState(() => project && {
    scope: { cidrs: project.cidrs, ports: project.ports },
    targetInputs: project.targetInputs ?? project.cidrs,
    settings: { description: project.description },
  })
  const [name, setName] = useState(project?.displayName ?? "")
  const [org, setOrg] = useState(project?.organizationId ?? 0)
  const [targetsText, setTargetsText] = useState(() => (project?.targetInputs ?? project?.cidrs ?? []).join("\n"))
  const [ports, setPorts] = useState(() => formatProjectPorts(project?.ports ?? []))
  const [description, setDescription] = useState(project?.description ?? "")
  const [error, setError] = useState("")
  const editable = !project || project.canEditScope === true
  const busy = project ? update.isPending : create.isPending

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!editable || busy) return
    const parsedPorts = parseProjectPorts(ports)
    if (!parsedPorts || (project && !parsedPorts.length)) {
      setError(t("invalidPorts"))
      return
    }
    const targetInputs = [...new Set(targetsText.split(/[\s,，;；]+/).filter(Boolean))]
    const scope = { cidrs: previous?.scope.cidrs ?? [], ports: parsedPorts, targetInputs }
    const settings = { description }
    setError("")
    try {
      if (project && previous) {
        await update.mutateAsync({ id: project.id, input: { ...scope, previous: previous.scope, previousTargetInputs: previous.targetInputs, settings, previousSettings: previous.settings } })
      } else {
        const created = await create.mutateAsync({ ...scope, ...settings, displayName: name, organizationId: org })
        router.push(`/internal-pentest/projects/${created.id}/`)
      }
      onClose()
    } catch (reason) {
      setError(getErrorMessage(reason))
    }
  }

  return (
    <Dialog open onOpenChange={open => { if (!open && !busy) onClose() }}>
      <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{t(project ? "title" : "createTitle")}</DialogTitle>
          <DialogDescription className="sr-only">{t("formDescription")}</DialogDescription>
        </DialogHeader>
        <form className="space-y-4" onSubmit={submit}>
          <fieldset className="min-w-0 space-y-4" disabled={busy}>
            <div className="grid gap-3 sm:grid-cols-2">
              <label className="block min-w-0 space-y-1 text-sm">{t("name")}
                <Input required maxLength={200} value={name} readOnly={Boolean(project)} onChange={event => setName(event.target.value)} />
              </label>
              {project ? <label className="block min-w-0 space-y-1 text-sm">{t("organization")}<Input readOnly value={project.organizationName} /></label>
                : <div className="min-w-0 space-y-1 text-sm"><span>{t("organization")}</span><IntranetOrganizationSelect value={org} onChange={setOrg} /></div>}
            </div>
            <div className="min-w-0 space-y-2">
              <label className="block space-y-1 text-sm">{t("targets")}
                <Textarea rows={8} className="field-sizing-fixed min-h-48 max-h-[45vh] resize-y font-mono leading-6"
                  value={targetsText} required readOnly={!editable} wrap="off" spellCheck={false} autoCapitalize="off" autoCorrect="off"
                  placeholder={"192.0.2.10\n192.0.2.0/28\nserver.example.internal"}
                  onChange={event => setTargetsText(event.target.value)} />
              </label>
              {editable && <p className="text-xs text-muted-foreground">{t("addressesHint")}</p>}
            </div>
            <div className="space-y-1">
              <label className="block space-y-1 text-sm">{t("ports")}
                <Input className="font-mono" value={ports} readOnly={!editable} required={Boolean(project)}
                  placeholder={project ? "80, 443, 8000-8010" : t("defaultPorts")} onChange={event => setPorts(event.target.value)} />
              </label>
              {editable && <p className="text-xs text-muted-foreground">{t("portsHint")}</p>}
            </div>
            <label className="block space-y-1 text-sm">{t("notes")}
              <Textarea maxLength={4000} value={description} readOnly={!editable} onChange={event => setDescription(event.target.value)} />
            </label>
          </fieldset>
          {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
          <DialogFooter>
            <Button type="button" variant="outline" disabled={busy} onClick={onClose}>{actions(editable ? "cancel" : "close")}</Button>
            {editable && <Button type="submit" loading={busy} loadingLabel={project ? actions("saving") : t("creating")}
              disabled={!org || !name.trim() || !targetsText.trim() || Boolean(project && !ports.trim())}>
              {project ? actions("save") : t("create")}
            </Button>}
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
