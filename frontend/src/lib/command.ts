/** What is run: a command for the shell, or a list that is run without one. */
interface Command {
  command?: string
  args?: string[] | null
}

/** One line for both forms. A list is written as in a Dockerfile: ["sleep", "60"]. */
export function commandText({ command, args }: Command): string {
  if (command || !args?.length) return command ?? ''
  return `[${args.map((arg) => JSON.stringify(arg)).join(', ')}]`
}

// Keep independent drafts so switching modes never reinterprets user input.
export interface CommandDraft {
  mode: 'command' | 'args'
  command: string
  args: string
}

export function commandDraft(spec: Command = {}): CommandDraft {
  return {
    mode: spec.args?.length ? 'args' : 'command',
    command: spec.command ?? '',
    args: spec.args?.length ? commandText({ args: spec.args }) : '',
  }
}

export function parseCommand(draft: CommandDraft): { command?: string; args?: string[] } {
  if (draft.mode === 'command') {
    if (!draft.command.trim()) throw new Error('Command is required.')
    return { command: draft.command, args: undefined }
  }
  let args: unknown
  try {
    args = JSON.parse(draft.args)
  } catch {
    throw new Error('Args must be a JSON array, e.g. ["sleep", "60"].')
  }
  if (!Array.isArray(args) || !args.every((arg) => typeof arg === 'string')) {
    throw new Error('Args must be an array of strings.')
  }
  if (!args[0]?.trim()) throw new Error('The first item in Args must be the executable.')
  return { command: undefined, args }
}
