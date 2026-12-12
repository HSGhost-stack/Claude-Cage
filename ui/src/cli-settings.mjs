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
