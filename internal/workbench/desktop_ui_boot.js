// Loaded synchronously by the host before the independently released page.
// A failed page gets exactly one retry using only the shell's embedded files.
(() => {
  const release = document.currentScript.dataset.release;
  const key = "cage.failedDesktopUI";
  let failed = false;
  function fallback() {
    if (failed) return;
    failed = true;
    try { sessionStorage.setItem(key, release); } catch { /* storage is optional */ }
    const url = new URL(location.href);
    url.searchParams.set("cage-bundled", "1");
    location.replace(url.href);
  }
  try { if (sessionStorage.getItem(key) === release) return fallback(); } catch { /* continue */ }
  function resourceFailed(event) {
    const tag = event.target;
    if (tag?.tagName === "SCRIPT" || (tag?.tagName === "LINK" && tag.rel === "stylesheet")) fallback();
  }
  window.addEventListener("error", resourceFailed, true);
  window.addEventListener("vite:preloadError", fallback);
  window.addEventListener("cage-ui-failed", fallback);
  setTimeout(() => {
    if (!document.querySelector("#root > *")) fallback();
    window.removeEventListener("error", resourceFailed, true);
    window.removeEventListener("vite:preloadError", fallback);
    window.removeEventListener("cage-ui-failed", fallback);
  }, 20000);
})();
