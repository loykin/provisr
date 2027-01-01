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

/** The reverse of commandText. */
export function parseCommand(text: string): { command?: string; args?: string[] } {
  // No shell command starts like this; [ -f x ] has no quote there.
  if (!/^\s*\[\s*"/.test(text)) return { command: text, args: undefined }
  let args: unknown
  try {
    args = JSON.parse(text)
  } catch {
    args = undefined
  }
  if (!Array.isArray(args) || !args.every((arg) => typeof arg === 'string')) {
    throw new Error('The command is not a valid list. Write it as ["program", "argument"].')
  }
  return { command: undefined, args }
}
