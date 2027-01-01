import type { CommandDraft } from '@/lib/command'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { StackedFormField } from './stacked-form-field'

export function CommandField({ value, onChange }: {
  value: CommandDraft
  onChange: (next: CommandDraft) => void
}) {
  const { mode } = value
  return (
    <StackedFormField
      label="Execution mode"
      required
      description={mode === 'args'
        ? 'JSON array of strings. The first item is the executable. No shell is used.'
        : 'Enter a command line. Shell expressions are supported.'}
    >
      <div role="group" aria-label="Execution mode" className="inline-flex rounded-md bg-muted p-1">
        {(['command', 'args'] as const).map((option) => (
          <button
            key={option}
            type="button"
            aria-pressed={mode === option}
            className="rounded px-3 py-1 text-xs font-medium text-muted-foreground aria-pressed:bg-background aria-pressed:text-foreground aria-pressed:shadow-sm"
            onClick={() => onChange({ ...value, mode: option })}
          >
            {option === 'command' ? 'Command' : 'Args'}
          </button>
        ))}
      </div>
      {mode === 'command' ? (
        <Input aria-label="Command" required placeholder="sleep 60" value={value.command}
          onChange={(e) => onChange({ ...value, command: e.target.value })} />
      ) : (
        <Textarea aria-label="Args" required placeholder='["sleep", "60"]' value={value.args}
          className="font-mono" onChange={(e) => onChange({ ...value, args: e.target.value })} />
      )}
    </StackedFormField>
  )
}
