// The exporter inserts the same markup and runtime used by the standalone page.
// Keep every invocation inside its own scope, including timers and event handlers.
const markup = /* RPC_MARKUP */ "";
function start(rpcMount) {
  /* RPC_RUNTIME */
}

const mounts = new WeakMap();
export function mount(container, {locale = "zh", baseURL = new URL(".", import.meta.url), onNavigate} = {}) {
  mounts.get(container)?.();
  const host = document.createElement("div");
  const root = host.attachShadow({mode:"open"});
  const body = document.createElement("div");
  body.className = "rpc-root";
  body.dataset.mode = "replay";
  body.lang = locale === "en" ? "en" : "zh-CN";
  body.innerHTML = markup;
  body.querySelectorAll(".live-only").forEach(node => node.remove());
  host.hidden = true;
  container.append(host);

  const controller = new AbortController();
  const {signal} = controller;
  const version = new URL(import.meta.url).searchParams.get("v");
  function asset(path) {
    const url = new URL(path, new URL(baseURL, document.baseURI));
    if (version) url.searchParams.set("v", version);
    return url.href;
  }
  const theme = container.closest("[data-theme]") || document.documentElement;
  const syncTheme = () => { body.dataset.theme = theme.dataset.theme || "light"; };
  const observer = new MutationObserver(syncTheme);
  observer.observe(theme, {attributes:true, attributeFilter:["data-theme"]});
  syncTheme();
  function unmount() {
    if (signal.aborted) return;
    controller.abort();
    observer.disconnect();
    host.remove();
    mounts.delete(container);
  }
  mounts.set(container, unmount);

  function stylesheet(path) {
    return new Promise((resolve, reject) => {
      const link = document.createElement("link");
      link.rel = "stylesheet";
      link.href = asset(path);
      link.onload = resolve;
      link.onerror = () => reject(Error("Cannot load "+path));
      signal.addEventListener("abort", () => reject(signal.reason), {once:true});
      root.append(link);
    });
  }

  async function initialize() {
    const [messages] = await Promise.all([
      locale === "en" ? fetch(asset("data/en.json"),{signal}).then(r=>r.json()) : null,
      stylesheet("web/style.css"), stylesheet("web/lab.css")
    ]);
    signal.throwIfAborted();
    if (messages) {
      // Translate static labels before attaching the fragment, including the
      // inert node-card template. Dynamic values are localized by the renderers.
      for (const part of [body, body.querySelector("#card").content]) {
        const walker = document.createTreeWalker(part, NodeFilter.SHOW_TEXT);
        for (let node; (node=walker.nextNode()); ) {
          const key = node.data.trim();
          if (Object.hasOwn(messages,key)) node.data = messages[key];
        }
        for (const el of part.querySelectorAll("[title],[aria-label]")) {
          for (const attr of ["title","aria-label"]) {
            const key = el.getAttribute(attr);
            if (Object.hasOwn(messages,key)) el.setAttribute(attr,messages[key]);
          }
        }
      }
    }
    root.append(body);
    const options = {root,body,asset,signal,locale,messages,onNavigate};
    start(options);
    await options.ready;
    signal.throwIfAborted();
    host.hidden = false;
  }
  return {ready: initialize().catch(error => {unmount(); throw error}), unmount};
}
