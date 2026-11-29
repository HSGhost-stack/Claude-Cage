// What the plugin review page works out from a draft and the version it
// replaces: a line diff of one file, and what the user agreed to and entered
// for the old version that the new one keeps.

// The most lines either side may have before a file is shown whole.
export const DIFF_LINE_LIMIT = 4000;

// lineDiff compares two texts line by line. It returns { tooLarge } when
// either has more than limit lines, else { rows }, each { type, text } with
// type "same", "add" or "del", in order.
export function lineDiff(before, after, limit = DIFF_LINE_LIMIT) {
  const a = splitLines(before), b = splitLines(after);
  if (a.length > limit || b.length > limit) return { tooLarge: true, rows: [] };
  // Common lines at both ends need no table.
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start++;
  let endA = a.length, endB = b.length;
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) { endA--; endB--; }
  const midA = a.slice(start, endA), midB = b.slice(start, endB);
  const n = midA.length, m = midB.length;
  // lcs[i][j] is the longest common run of midA[i..] and midB[j..].
  const lcs = Array.from({ length: n + 1 }, () => new Uint32Array(m + 1));
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) {
      lcs[i][j] = midA[i] === midB[j] ? lcs[i + 1][j + 1] + 1 : Math.max(lcs[i + 1][j], lcs[i][j + 1]);
    }
  }
  const rows = a.slice(0, start).map(text => ({ type: "same", text }));
  let i = 0, j = 0;
  while (i < n || j < m) {
    if (i < n && j < m && midA[i] === midB[j]) { rows.push({ type: "same", text: midA[i] }); i++; j++; }
    // Removed lines come before the lines that replace them.
    else if (i < n && (j >= m || lcs[i + 1][j] >= lcs[i][j + 1])) { rows.push({ type: "del", text: midA[i] }); i++; }
    else { rows.push({ type: "add", text: midB[j] }); j++; }
  }
  for (const text of a.slice(endA)) rows.push({ type: "same", text });
  return { tooLarge: false, rows };
}

function splitLines(text) {
  if (!text) return [];
  const lines = String(text).split("\n");
  if (lines[lines.length - 1] === "") lines.pop();
  return lines;
}

// permissionChange is what the draft adds to and removes from the installed
// version's permissions, and whether where it runs changes with kind.
export function permissionChange(draft, kind) {
  const changes = draft?.changes;
  if (!changes) return { added: [], removed: [], moved: false, surface: [], any: false };
  const added = changes.permissions_added || [], removed = changes.permissions_removed || [];
  const surface = changes.surface || [];
  const moved = Boolean(kind && changes.previous_kind && kind !== changes.previous_kind);
  return { added, removed, moved, surface, any: added.length > 0 || removed.length > 0 || moved || surface.length > 0 };
}

// grantOutcome says what happens to "always allow" for the installed
// version: "none" when there is none, "kept" when the new version runs in
// the same place with the same permissions and never reaches the network,
// else "revoked".
export function grantOutcome(draft, kind) {
  const changes = draft?.changes;
  if (!changes?.had_always) return "none";
  const { added, removed, moved } = permissionChange(draft, kind);
  const network = (draft.permissions || []).includes("network");
  return !added.length && !removed.length && !moved && !network ? "kept" : "revoked";
}

// settingsOutcome says what happens to what the user entered for the
// installed version: "none", "kept" when it runs in the same place with
// settings of the same ids, variables and types, else "cleared".
export function settingsOutcome(draft, kind) {
  const changes = draft?.changes;
  if (!changes?.had_settings) return "none";
  return changes.settings_same && !permissionChange(draft, kind).moved ? "kept" : "cleared";
}

// marketPermissionChange compares an installed plugin's permissions with
// the market version offered.
export function marketPermissionChange(installed, offered) {
  const before = installed || [], after = offered || [];
  return { added: after.filter(p => !before.includes(p)), removed: before.filter(p => !after.includes(p)) };
}

// declaresTools reports whether an item's first server declares its tools.
// A forwarded service, or an item with no server, needs no declaration.
export function declaresTools(item) {
  const server = item?.contributes?.mcp_servers?.[0];
  if (!server || server.proxy) return true;
  return Boolean(server.declared);
}
