// Parsing and formatting for user-configured desktop application launch arguments.
// Arguments are split into an argv array (never passed to a shell).

export function parseLaunchArgs(input) {
  const text = String(input ?? "");
  const args = [];
  let current = "";
  let inToken = false;
  let quote = "";

  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (quote) {
      if (ch === "\\" && quote === "\"" && i + 1 < text.length && (text[i + 1] === "\"" || text[i + 1] === "\\")) {
        current += text[i + 1];
        i++;
      } else if (ch === quote) {
        quote = "";
      } else {
        current += ch;
      }
      inToken = true;
      continue;
    }
    if (ch === "\"" || ch === "'") {
      quote = ch;
      inToken = true;
      continue;
    }
    if (ch === "\\" && i + 1 < text.length && /[\s"'\\]/.test(text[i + 1])) {
      current += text[i + 1];
      i++;
      inToken = true;
      continue;
    }
    if (/\s/.test(ch)) {
      if (inToken) {
        args.push(current);
        current = "";
        inToken = false;
      }
      continue;
    }
    current += ch;
    inToken = true;
  }

  if (quote) {
    return { args: [], error: "启动参数引号未闭合" };
  }
  if (inToken) {
    args.push(current);
  }
  return { args, error: "" };
}

export function formatLaunchArgs(args) {
  if (!Array.isArray(args) || args.length === 0) return "";
  return args.map((arg) => {
    const value = String(arg);
    if (!value || /[\s"'\\]/.test(value)) {
      return `"${value.replace(/\\/g, "\\\\").replace(/"/g, "\\\"")}"`;
    }
    return value;
  }).join(" ");
}

export function sameLaunchArgs(a, b) {
  const left = Array.isArray(a) ? a : [];
  const right = Array.isArray(b) ? b : [];
  return left.length === right.length && left.every((item, index) => item === right[index]);
}
