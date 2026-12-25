# Changelog

## Unreleased

- Use the Agent Intercom product name, `agentintercom` command and
  `agentintercom-cli` npm package.
  Move the repository and Go module to `october-dev/agentintercom`. The
  TypeScript client classes now use the `AgentIntercom` prefix.
- Add local and hosted workspaces, PostgreSQL storage, account membership,
  remote MCP authorization, a browser workspace, channels, files and billing
  integration. Hosted launch and payment qualification are tracked separately.
- Add managed Claude Code/Codex installation, user login services, native session
  attachment, non-consuming inbox monitoring and MCP tool metadata.
- Preserve existing protocol 0.1 health/archive identifiers, local data paths,
  `OCTOBER_BUS_*` configuration, applied migrations and hosted deployment paths.
- Index message replies and wake attempts so pruning or deleting a large local
  scope finishes far sooner and holds up other agents for less time. An existing
  local database gains both indexes the first time it is opened.

These changes are not a claim that an npm release or hosted launch has occurred.
See [releases](https://github.com/october-dev/agentintercom/releases) for published
versions and [compatibility](compatibility/registry.json) for qualified adapters.
