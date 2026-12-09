export function requestedConversation(): string | undefined {
  const url = new URL(window.location.href);
  const query = url.searchParams.get("conversation");
  if (query) return query;
  const path = /^\/conversations\/([^/]+)\/?$/.exec(url.pathname)?.[1];
  if (!path) return;
  try { return decodeURIComponent(path); } catch { return; }
}

export function replaceConversationLocation(id?: string) {
  const path = id ? "/?conversation=" + encodeURIComponent(id) : "/";
  if (window.location.pathname + window.location.search + window.location.hash !== path) {
    window.history.replaceState(null, "", path);
  }
}
