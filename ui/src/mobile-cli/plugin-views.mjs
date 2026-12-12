// Pure helpers of what plugins add to the phone, kept apart so they can be
// tested without a browser.

// viewKey names a plugin's view on the phone: "<plugin>/<view>".
export const viewKey = view => view.plugin + "/" + view.id;

// resultText is what an action's tool answered, as a short text to show.
export function resultText(result) {
  const text = (result?.content || []).filter(part => part?.type === "text" && typeof part.text === "string").map(part => part.text).join("\n").trim();
  return text.length > 300 ? text.slice(0, 300) + "…" : text;
}
