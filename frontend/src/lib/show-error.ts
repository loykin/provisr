export function showError(err: unknown, fallback: string): void {
  window.alert(err instanceof Error ? err.message : fallback)
}
