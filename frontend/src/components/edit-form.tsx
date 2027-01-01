import { useState, type FormEvent, type ReactNode } from 'react'
import { DataBodyTemplate } from '@loykin/designkit'
import { useSidePanel } from '@loykin/side-panel'
import { Button } from '@/components/ui/button'

// The form of every edit panel. The fields are DataBodyTemplate groups, which
// only work inside a DataBodyTemplate, as on the register pages.
export function EditForm({
  saveLabel,
  validate,
  onSave,
  children,
}: {
  saveLabel: string
  /** Returns what is wrong with the input, if anything. */
  validate: () => string | null | undefined
  onSave: () => Promise<unknown>
  children: ReactNode
}) {
  const { close } = useSidePanel()
  const [error, setError] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)

  async function handleSubmit(e: FormEvent) {
    e.preventDefault()
    const invalid = validate()
    setError(invalid ?? null)
    if (invalid) return
    setSaving(true)
    try {
      await onSave()
      await close()
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to save.')
    } finally {
      setSaving(false)
    }
  }

  return (
    <form className="flex h-full flex-col" onSubmit={(e) => void handleSubmit(e)}>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <DataBodyTemplate>{children}</DataBodyTemplate>
      </div>
      {error && <p className="px-4 py-2 text-sm text-destructive">{error}</p>}
      <div className="flex justify-end gap-2 border-t border-border p-4">
        <Button type="button" variant="ghost" onClick={() => void close()}>
          Cancel
        </Button>
        <Button type="submit" disabled={saving}>
          {saveLabel}
        </Button>
      </div>
    </form>
  )
}
