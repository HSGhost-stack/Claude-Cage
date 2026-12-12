// Missing and disabled defaults both require an explicit choice.
export function availableDefault(agents, cli) {
  const id = cli?.default;
  return id && !cli.disabled.includes(id) && agents.some(a => a.id === id && a.terminal && !a.problem) ? id : "";
}

export function updateCLI(agents, cli, id, enabled) {
  const disabled = new Set(cli.disabled);
  if (enabled) disabled.delete(id);
  else disabled.add(id);
  const next = { ...cli, disabled: [...disabled] };
  return { ...next, default: availableDefault(agents, next) };
}

// The registry reports winners separately from offline providers and
// collisions. Surface both without disabling the other parts of an agent.
export function providerRows(agents) {
  return (agents || []).flatMap(agent => {
    const providers = agent.providers || {};
    const issues = agent.provider_issues || [];
    const rows = Object.entries(providers).map(([capability, plugin]) => ({
      capability, plugin, code: issues.find(i => i.capability === capability && i.plugin === plugin)?.code || "",
    }));
    for (const issue of issues) {
      if (!Object.hasOwn(providers, issue.capability) || providers[issue.capability] !== issue.plugin) rows.push(issue);
    }
    return rows.map(row => ({ ...row, agent: agent.title || agent.id }));
  });
}
