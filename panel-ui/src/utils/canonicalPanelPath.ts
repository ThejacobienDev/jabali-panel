export function canonicalPanelPath(path: string): string {
  return path.replace(
    /^\/jabali-(admin|panel)(?=\/|\?|#|$)/i,
    (_, shell: string) => `/yaseir-${shell.toLowerCase()}`,
  );
}
