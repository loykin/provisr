// oxlint-disable react/only-export-components -- create pages and edit panels intentionally share one form state conversion boundary
import { useState } from 'react'
import { X } from 'lucide-react'
import { DataBodyTemplate, PanelTemplate } from '@loykin/designkit'
import { useSidePanel } from '@loykin/side-panel'
import { EditForm } from '@/components/edit-form'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { LifecycleHookEditor, hasLifecycleHooks, validateLifecycleHooks } from '@/components/lifecycle-hook-editor'
import type { LifecycleHooks } from '@/components/lifecycle-hooks'
import { StackedFormField } from '@/components/stacked-form-field'
import { useJob, useUpdateJob } from './queries'
import type { JobSpec } from './types'

export interface JobFormState {
  name: string
  command: string
  workDir: string
  env: string
  parallelism: string
  completions: string
  backoffLimit: string
  activeDeadlineSeconds: string
  lifecycle: LifecycleHooks
}

export function specToForm(spec: JobSpec): JobFormState {
  return {
    name: spec.name,
    command: spec.command ?? (spec.args ?? []).join(' '),
    workDir: spec.work_dir ?? '',
    env: (spec.env ?? []).join('\n'),
    parallelism: spec.parallelism ? String(spec.parallelism) : '',
    completions: spec.completions ? String(spec.completions) : '',
    backoffLimit: spec.backoff_limit === undefined ? '' : String(spec.backoff_limit),
    activeDeadlineSeconds: spec.active_deadline_seconds ? String(spec.active_deadline_seconds) : '',
    lifecycle: spec.lifecycle ?? {},
  }
}

function optionalPositiveInt(value: string): number | undefined {
  const n = Number(value)
  return Number.isFinite(n) && n > 0 ? n : undefined
}

export function formToSpec(form: JobFormState, base?: JobSpec): JobSpec {
  const env = form.env
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean)
  const baseArgsCommand = base?.args && base.args.length > 0 ? base.args.join(' ') : undefined
  const keepArgs = Boolean(baseArgsCommand && !base?.command && form.command === baseArgsCommand)
  return {
    ...base,
    name: form.name.trim(),
    command: keepArgs ? undefined : form.command,
    args: keepArgs ? base?.args : undefined,
    work_dir: form.workDir.trim() || undefined,
    env: env.length > 0 ? env : undefined,
    parallelism: optionalPositiveInt(form.parallelism),
    completions: optionalPositiveInt(form.completions),
    backoff_limit: form.backoffLimit.trim() === '0' ? 0 : optionalPositiveInt(form.backoffLimit),
    active_deadline_seconds: optionalPositiveInt(form.activeDeadlineSeconds),
    lifecycle: hasLifecycleHooks(form.lifecycle) ? form.lifecycle : undefined,
  }
}

export function JobFormFields({
  mode,
  form,
  setForm,
}: {
  mode: 'create' | 'edit'
  form: JobFormState
  setForm: (updater: (f: JobFormState) => JobFormState) => void
}) {
  return (
    <>
    <DataBodyTemplate.Group
      layout="stacked"
      title="General"
      description="Job identity, command, and execution environment."
    >
      <StackedFormField label="Name" required>
        <Input
		  aria-label="Name"
          value={form.name}
          disabled={mode === 'edit'}
          onChange={(e) => setForm((f) => ({ ...f, name: e.target.value }))}
          required
        />
      </StackedFormField>
      <StackedFormField label="Command" required>
        <Input
		  aria-label="Command"
          placeholder="e.g. /usr/bin/backup.sh"
          value={form.command}
          onChange={(e) => setForm((f) => ({ ...f, command: e.target.value }))}
          required
        />
      </StackedFormField>
      <StackedFormField label="Working directory">
        <Input
		  aria-label="Working directory"
          placeholder="(optional) absolute path"
          value={form.workDir}
          onChange={(e) => setForm((f) => ({ ...f, workDir: e.target.value }))}
        />
      </StackedFormField>
      <StackedFormField label="Environment" description="One KEY=VALUE per line">
        <Textarea
		  aria-label="Environment"
          rows={4}
          className="font-mono text-xs"
          value={form.env}
          onChange={(e) => setForm((f) => ({ ...f, env: e.target.value }))}
        />
      </StackedFormField>
    </DataBodyTemplate.Group>
    <DataBodyTemplate.Group
      layout="stacked"
      title="Execution"
      description="Completion, retry, and deadline behavior."
    >
      <StackedFormField label="Parallelism">
        <Input
		  aria-label="Parallelism"
          type="number"
          min={1}
          placeholder="1"
          value={form.parallelism}
          onChange={(e) => setForm((f) => ({ ...f, parallelism: e.target.value }))}
        />
      </StackedFormField>
      <StackedFormField label="Completions">
        <Input
		  aria-label="Completions"
          type="number"
          min={1}
          placeholder="1"
          value={form.completions}
          onChange={(e) => setForm((f) => ({ ...f, completions: e.target.value }))}
        />
      </StackedFormField>
      <StackedFormField label="Backoff limit" description="How often failed runs are tried again; 0 for never">
        <Input
		  aria-label="Backoff limit"
          type="number"
          min={0}
          placeholder="6"
          value={form.backoffLimit}
          onChange={(e) => setForm((f) => ({ ...f, backoffLimit: e.target.value }))}
        />
      </StackedFormField>
      <StackedFormField label="Active deadline seconds">
        <Input
		  aria-label="Active deadline seconds"
          type="number"
          min={1}
          value={form.activeDeadlineSeconds}
          onChange={(e) => setForm((f) => ({ ...f, activeDeadlineSeconds: e.target.value }))}
        />
      </StackedFormField>
    </DataBodyTemplate.Group>
    <DataBodyTemplate.Group
      layout="stacked"
      title="Lifecycle"
      description="Commands run around job process transitions."
    >
      <StackedFormField
        label="Lifecycle hooks"
        description="Commands run before/after the job starts or stops"
      >
        <LifecycleHookEditor
          value={form.lifecycle}
          onChange={(lifecycle) => setForm((f) => ({ ...f, lifecycle }))}
        />
      </StackedFormField>
    </DataBodyTemplate.Group>
    </>
  )
}

function JobEditForm({ spec }: { spec: JobSpec }) {
  const [form, setForm] = useState(() => specToForm(spec))
  const update = useUpdateJob()

  function validate() {
    if (!form.name.trim() || !form.command.trim()) return 'Name and command are required.'
    return validateLifecycleHooks(form.lifecycle)
  }

  return (
    <EditForm
      saveLabel="Save &amp; restart job"
      validate={validate}
      onSave={() => update.mutateAsync(formToSpec(form, spec))}
    >
      <JobFormFields mode="edit" form={form} setForm={setForm} />
    </EditForm>
  )
}

export function JobEditPanel({ name }: { name: string }) {
  const { close } = useSidePanel()
  const { data: job, error, isLoading } = useJob(name, true)
  const closeBtn = (
    <Button variant="ghost" size="icon-sm" onClick={() => void close()}>
      <X className="h-3.5 w-3.5" />
    </Button>
  )

  if (isLoading || !job) {
    return (
      <PanelTemplate eyebrow="Job" title={`Edit ${name}`} actions={closeBtn}>
        <p className="text-sm text-muted-foreground">
          {error ? 'Failed to load job spec.' : 'Loading…'}
        </p>
      </PanelTemplate>
    )
  }

  return (
    <PanelTemplate eyebrow="Job" title={`Edit ${name}`} actions={closeBtn}>
      <JobEditForm spec={job} />
    </PanelTemplate>
  )
}
