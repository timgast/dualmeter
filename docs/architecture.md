# Architecture

DualMeter has three independent layers:

1. **Host bridge** owns credentials, provider-specific parsing, cache policy,
   activity state, and the LAN API.
2. **Shared contract** owns the stable data vocabulary used by every device.
3. **Firmware** owns networking, persistent display configuration, rendering,
   status treatment, and device controls.

This separation is intentional. Personal-account usage values are not a stable
cross-provider API, whereas the display protocol can stay stable even if a
provider reader must be replaced.

## Source policy

| Provider | Primary baseline source | Fallback | Never do |
| --- | --- | --- | --- |
| Claude | One-token request and rate-limit response headers | Last valid snapshot, then unavailable | Put OAuth credentials on an ESP32 |
| Codex | Local `codex app-server` `account/rateLimits/read` response | Last valid snapshot, then unavailable | Infer subscription limits from raw token counts |

The Claude headers and Codex app-server shape are intentionally isolated behind
small source adapters. They are subject to change. The device only sees the
schema in `docs/protocol.md`.

The Codex adapter classifies a rate-limit window using its reported duration,
not its `primary` or `secondary` position. This keeps a weekly-only response
truthful: it populates `weekly` and leaves `session` unavailable. When the
same app-server response includes `rateLimitResetCredits`, the available count
is exposed as `banked_resets`; it is never inferred from usage.

## Transport

Both displays use authenticated HTTP over the local Wi-Fi network in the
baseline. This allows both devices to show the same snapshot independently and
avoids a one-host BLE ownership limitation. BLE can be added as a push transport
for the Waveshare board later without changing the dashboard schema.

The default host bind is loopback. A LAN bind must use an access token stored in
the device's Preferences namespace. Health checks remain unauthenticated and
reveal no provider data.

## Staleness

Each successful provider poll records `updated_at`. A failing poll preserves
the prior values, sets the provider health to `stale`, and includes a compact
error code. Firmware must visually dim stale values; it must never render stale
values as zero.

## Activity states

The canonical state precedence is:

```text
error > limited > attention > working > thinking > completed > idle > sleep
```

Provider adapters and hooks post this shared vocabulary. Firmware maps those
states to a compact card-header dot and label while keeping the Claude and
ChatGPT/OpenAI marks stable and recognizable. Working states use the provider
accent; completion is green; user attention and limits are amber; errors are
red; idle and offline states are slate.

## Opt-in lifecycle hooks

The bridge accepts short-lived activity events independently from the slower
provider-usage poll. `dualmeter hooks install <claude|codex>` previews a
user-wide integration, and `--apply` is required before it writes anything.
The installer merges only its marked command handlers, makes a timestamped
backup, and can later remove only those handlers. Its generated local helper
loads the existing private DualMeter configuration at event time, so the
display token is never stored in Claude Code or Codex configuration.

Claude uses prompt, pre-tool, permission, tool-failure, stop, and stop-failure
events. Codex uses prompt, pre-tool, permission, stop, and a PostToolUse
handler that recognizes structured failures such as nonzero exit status. A
completion event is deliberately brief; the next local snapshot returns the
card to its normal idle state.

Claude Desktop Chat does not run Claude Code hooks. The optional
`plugins/dualmeter-claude-cowork` package provides the equivalent lifecycle
mapping for Cowork, whose plugin hooks run locally in Claude Desktop. Its shell
wrapper ignores hook stdin entirely and invokes the existing private helper
with fixed state/detail values only; no prompts, tool calls, responses, files,
or provider credentials enter the DualMeter protocol.
