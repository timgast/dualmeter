# DualMeter activity for Claude Cowork

This is a local Claude plugin for **Cowork in Claude Desktop**. It reports only
fixed lifecycle state words to the local DualMeter bridge:

- prompt submitted -> `THINKING`
- a tool starts -> `WORKING`
- the turn stops -> `DONE` briefly, then normal `IDLE`

It does **not** read or transmit prompts, tool input, tool output, files, or
Claude credentials. The plugin invokes the local owner-only DualMeter helper,
which reads the existing bridge configuration at runtime.

## Prerequisite

Install the normal Claude integration once so the private helper exists:

```sh
go run ./cmd/dualmeter hooks install claude --apply
```

On macOS this creates:

```text
~/Library/Application Support/dualmeter/hooks/dualmeter-hook
```

## Install in Claude Desktop

1. In Claude Desktop, open **Cowork** and then **Customize**.
2. Choose the option to upload a custom plugin.
3. Upload `dualmeter-claude-cowork.zip` built from this directory.
4. Enable the plugin for the Cowork session, then start a task.

Claude Desktop Chat does not run plugin hooks, so this package intentionally
targets Cowork rather than regular chat.

Cowork's current command-hook API does not expose reliable approval or failure
events. Those states remain available through the Claude Code integration; this
plugin deliberately reports only the supported prompt, tool, and completion
events.

## Package locally

From the repository root:

```sh
mkdir -p dist
cd plugins/dualmeter-claude-cowork
zip -r ../../dist/dualmeter-claude-cowork.zip .
```

The root-level `.claude-plugin/plugin.json` and `hooks/hooks.json` paths are
intentional; Claude recognizes plugins from this structure.
