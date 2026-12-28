// Kingdom's preview bridge. In Kingdom's Preview pane it tells the pane
// which page the app shows and whether it can go back or forward, and it
// steps through the frame's own history when the pane asks. It does nothing
// in a tab of its own, and nothing for any other page that frames the app.
// It opens a page the pane asks for in the same frame, so Back returns.
(() => {
  if (window.parent === window) return;
  const kingdom = __KINGDOM_UI_ORIGIN__;
  const source = "kingdom-preview";
  const nav = window.navigation;
  // A browser that refuses to traverse a frame's history (WebKit) gets no
  // Back or Forward: history.back() could step Kingdom's own page instead.
  let traversable = Boolean(nav);
  const report = () =>
    window.parent.postMessage(
      {
        source,
        path: location.pathname + location.search + location.hash,
        canGoBack: traversable && nav.canGoBack,
        canGoForward: traversable && nav.canGoForward,
      },
      kingdom,
    );
  const traverse = (step) => {
    try {
      const result = step();
      result.committed.catch(refuse);
      result.finished.catch(() => {});
    } catch {
      refuse();
    }
  };
  const refuse = () => {
    traversable = false;
    report();
  };
  if (nav) {
    nav.addEventListener("currententrychange", report);
  } else {
    for (const name of ["pushState", "replaceState"]) {
      const original = history[name];
      history[name] = function (...args) {
        const result = original.apply(this, args);
        report();
        return result;
      };
    }
    addEventListener("popstate", report);
    addEventListener("hashchange", report);
  }
  addEventListener("message", (event) => {
    if (event.origin !== kingdom || event.source !== window.parent || event.data?.source !== source) return;
    if (event.data.action === "back" && traversable) traverse(() => nav.back());
    if (event.data.action === "forward" && traversable) traverse(() => nav.forward());
    if (event.data.action === "reload") location.reload();
    // Only a path on this origin: the pane never sends the app elsewhere.
    const path = event.data.path;
    if (event.data.action === "navigate" && typeof path === "string" && path.startsWith("/") && !path.startsWith("//")) location.assign(path);
  });
  report();
})();
