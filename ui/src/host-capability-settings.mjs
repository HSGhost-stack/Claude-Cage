// The capability table as the settings page shows it: what commands and
// plugins on this computer may do without asking.

// The capabilities, in the order the backend lists them.
export const capabilityIds = Object.freeze([
  "read_project", "write_project", "vcs_sync", "local_dev_service", "dev_tools",
  "screen_input", "delete_files", "outside_files", "plugin_network", "plugin_commands",
  "host_info", "system_change", "egress", "unrecognized",
]);

export function normalizeCapabilityView(raw) {
  const source = raw && typeof raw === "object" ? raw : {};
  const rows = Array.isArray(source.capabilities) ? source.capabilities : [];
  const capabilities = rows
    .filter((row) => row && capabilityIds.includes(row.id))
    .map((row) => ({
      id: row.id,
      mode: row.red_line ? "deny" : row.mode === "allow" && !row.no_always ? "allow" : "ask",
      default: row.default === "allow" ? "allow" : row.default === "deny" ? "deny" : "ask",
      red_line: Boolean(row.red_line),
      allow_on_timeout: Boolean(row.allow_on_timeout),
      assignable: Boolean(row.assignable),
      no_always: Boolean(row.no_always),
    }));
  const assigned = (Array.isArray(source.assigned) ? source.assigned : [])
    .filter((row) => row && typeof row.program === "string" && capabilityIds.includes(row.capability))
    .map((row) => ({ program: row.program, capability: row.capability }));
  const ports = (Array.isArray(source.ports) ? source.ports : []).filter((p) => Number.isInteger(p) && p > 0 && p < 65536);
  const lanHosts = (Array.isArray(source.lan_hosts) ? source.lan_hosts : []).filter((h) => typeof h === "string" && h);
  return { capabilities, assigned, ports, lanHosts };
}

// parsePorts reads a comma- or space-separated list of ports: the ports, or
// null when one is not a port.
export function parsePorts(text) {
  const parts = String(text ?? "").split(/[\s,，、]+/).filter(Boolean);
  const ports = [];
  for (const part of parts) {
    if (!/^\d+$/.test(part)) return null;
    const port = Number(part);
    if (port < 1 || port > 65535) return null;
    if (!ports.includes(port)) ports.push(port);
  }
  return ports.sort((a, b) => a - b);
}

// parseHosts reads a comma- or space-separated list of hosts; the backend
// checks each is a local network address.
export function parseHosts(text) {
  const hosts = [];
  for (const part of String(text ?? "").split(/[\s,，、]+/).filter(Boolean)) {
    if (!hosts.includes(part)) hosts.push(part);
  }
  return hosts;
}

export function formatList(values) {
  return values.join(", ");
}

// normalizeEgress reads the egress protection's state; anything unknown
// counts as broken, so the page never shows a missing protection as fine.
export function normalizeEgress(raw) {
  const source = raw && typeof raw === "object" ? raw : {};
  const states = ["ok", "missing", "mismatch", "broken", "unsupported"];
  return {
    state: states.includes(source.state) ? source.state : source.supported === false ? "unsupported" : "broken",
    detail: typeof source.detail === "string" ? source.detail : "",
    message: typeof source.message === "string" ? source.message : "",
    supported: source.supported !== false,
  };
}
