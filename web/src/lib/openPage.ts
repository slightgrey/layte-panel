/** Loads a page from scratch: nothing the panel keeps in memory survives. */
export function openPage(path: string) {
  window.location.assign(path);
}
