// Only canonical resource references belong in local storage. Never persist labels,
// permission flags, URL parameters or search terms.
const resourcePath = /^\/(?:authoring\/)?(?:problems|assessments)\/[a-f\d]{8}(?:-[a-f\d]{4}){3}-[a-f\d]{12}$/i;
const storagePrefix = 'simulsys.recent.';

export function readRecent(userId: string): string[] {
  try {
    const paths: unknown = JSON.parse(localStorage.getItem(storagePrefix + userId) ?? '[]');
    if (Array.isArray(paths)) return paths.filter(path => typeof path === 'string' && resourcePath.test(path)).slice(0, 8);
  } catch {
    // Storage may be unavailable or contain invalid data.
  }
  return [];
}

export function rememberVisit(userId: string, path: string) {
  if (!resourcePath.test(path)) return;
  const recent = readRecent(userId);
  if (recent[0] === path) return;
  try {
    localStorage.setItem(storagePrefix + userId, JSON.stringify([path, ...recent.filter(item => item !== path)].slice(0, 8)));
  } catch {
    // The current page remains accessible without browser history.
  }
}
