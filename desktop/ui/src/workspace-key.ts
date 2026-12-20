// Normalize drive letters and separators for comparison. Keep directory
// case, aliases and the original path for display and Core requests.
export function workspaceKey(path: string) {
  const key = path.replaceAll("/", "\\").replace(/^[a-z]:\\/, drive => drive.toUpperCase());
  return /^[A-Z]:\\+$/.test(key) ? key.slice(0, 3) : key.replace(/\\+$/, "");
}
