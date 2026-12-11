// Pure helpers of the phone's agent terminal, kept apart so they can be
// tested without a browser.

// A terminal's identifier as the host makes it.
export const terminalID = /^[0-9a-f]{16}$/;

// The most typed input one request carries, under the host's own limit
// (bytes; a character is at most four).
export const INPUT_CHARACTERS = 8000;

// Keys a phone's keyboard lacks, with what each sends.
export const terminalKeys = [
  ["Esc", "\x1b"], ["Tab", "\t"], ["Ctrl+C", "\x03"], ["Ctrl+D", "\x04"],
  ["←", "\x1b[D"], ["↑", "\x1b[A"], ["↓", "\x1b[B"], ["→", "\x1b[C"], ["⏎", "\r"],
];

export const terminalPath = (id) => "/terminals/" + encodeURIComponent(id);

// projectTerminals are the open agent terminals that belong to a project:
// started in its folder or in one of the folders bound to it.
export function projectTerminals(terminals, project) {
  const folders = project?.folders?.length ? project.folders : [project?.path];
  return (terminals || []).filter((terminal) => folders.includes(terminal.workspace));
}

// startAccount is the account a terminal started from the phone runs as:
// the scheduling's pick, or the application's own sign-in when the agent
// has accounts and none of them can be used yet.
export function startAccount(agent) {
  const accounts = agent?.accounts || [];
  return accounts.length && !accounts.some((account) => account.ready) ? "default" : "";
}

// decodeOutput turns a piece of output, sent as base64, into its bytes.
// The terminal decodes the bytes itself, across pieces that end inside a
// character.
export function decodeOutput(data) {
  if (!data) return new Uint8Array(0);
  const text = atob(data);
  const bytes = new Uint8Array(text.length);
  for (let i = 0; i < text.length; i++) bytes[i] = text.charCodeAt(i);
  return bytes;
}

// nextPosition is where the next read starts: the end of this piece, or
// the last position when the answer names none.
export function nextPosition(position, out) {
  return Number.isSafeInteger(out?.end) && out.end >= 0 ? out.end : position;
}

// inputPieces splits typed input into the piece to send now and the rest,
// never between the two halves of one character.
export function inputPieces(pending, limit = INPUT_CHARACTERS) {
  if (pending.length <= limit) return [pending, ""];
  let cut = limit;
  const code = pending.charCodeAt(cut - 1);
  if (code >= 0xd800 && code <= 0xdbff) cut--;
  return [pending.slice(0, cut), pending.slice(cut)];
}

// retryDelay is how long to wait before reading again after a failure:
// longer each time, to a limit.
export function retryDelay(failures) {
  return Math.min(8000, 1000 * 2 ** Math.min(failures, 3));
}
