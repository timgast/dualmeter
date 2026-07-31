# DualMeter

![DualMeter on a CYD, desk view](docs/images/cyd-live-desk-front.jpeg)

DualMeter is a local, privacy-preserving desk display for **Claude Code** and
**Codex** subscription usage. A host bridge reads the providers locally,
normalizes the results, and exposes one compact HTTP payload to ESP32 displays.

The first baseline includes:

- A dependency-free Go bridge with a versioned JSON contract.
- A real Claude rate-limit-header adapter, with macOS Keychain credential lookup.
- An optional Codex app-server rate-limit adapter.
- Activity events that map to a shared status vocabulary.
- A proven CYD (ESP32-2432S028R) Wi-Fi client and an experimental Waveshare
  ESP32-C6-Touch-AMOLED-2.16 target for the dual-card overview.
- Crisp, monochrome Claude and ChatGPT/OpenAI marks paired with provider-color
  accents; no mascot or pet glyphs.
- Mockups, architecture notes, sample config, fixtures, and automated tests.

It deliberately does **not** guess at Fable allocation. Codex reset credits are
shown only when the local Codex app-server supplies them; a local override
remains available when it does not.

## Architecture

```text
Claude Code credentials / headers ─┐
                                  ├─ DualMeter bridge ── HTTP/Wi-Fi ── CYD
Codex app-server rate limits ─────┘          │
Codex / Claude hook events ──────────────────┘
                                             └──────────── Waveshare C6 AMOLED (experimental)
```

Devices never receive provider credentials. They only receive a short-lived
display access token and the normalized dashboard response.

See [docs/architecture.md](docs/architecture.md) and
[docs/protocol.md](docs/protocol.md) for the full design.

## DualMeter on CYD

These are photographs of a live CYD running the current DualMeter overview.
The screen shows the Claude five-hour and seven-day windows, the available
Codex weekly limit, current work state, bridge health, reset times, and touch
navigation.

![DualMeter on a CYD, front view](docs/images/cyd-live-frontal.jpeg)

![DualMeter on a CYD, angled desk view](docs/images/cyd-live-desk-angle.jpeg)

## Release installer

The public installer uses GitHub Release binaries, verifies their SHA-256
checksums, generates an owner-only configuration only on the first install,
and registers a per-user service. It never uses `sudo`, and upgrades preserve
the device token and provider configuration.

```sh
curl -fsSL https://raw.githubusercontent.com/timgast/dualmeter/main/scripts/install.sh \
  | sh

# Windows PowerShell
irm https://raw.githubusercontent.com/timgast/dualmeter/main/scripts/install.ps1 | iex
```

Set `DUALMETER_VERSION=vX.Y.Z` before running either installer to pin a
specific release rather than use the current `latest` release. The Windows
installer accepts `-Uninstall`. On macOS/Linux, run the matching
`scripts/uninstall.sh` with `DUALMETER_UNINSTALL_CONFIRM=1`. Both paths retain
the private configuration so a reinstall does not require setting up displays
again.

Maintainers create a `v*` Git tag to trigger the included GitHub Actions
workflow. It builds macOS, Linux, and Windows assets plus `checksums.txt`, then
publishes them as one GitHub Release.

## Bridge quick start

1. Create an owner-only configuration outside the repository. This generates a
   random display token without printing it:

   ```sh
   go run ./cmd/dualmeter --init
   ```

2. The generated config listens on `0.0.0.0:8787` for the displays. In the CYD
   setup portal, set the Bridge URL to your Mac's LAN address and copy the
   generated `access_token` from the default configuration path: on macOS,
   `~/Library/Application Support/dualmeter/config.json`; on Linux,
   `~/.config/dualmeter/config.json`. Treat this value like a password; do not
   share it or commit the config file.

3. Run the bridge persistently on macOS. This copies the currently-built
   bridge into the private DualMeter support directory, registers a user
   LaunchAgent, starts it immediately, and verifies its local health endpoint.
   It survives terminal exits, crashes, and sleep/wake cycles:

   ```sh
   # Preview the exact paths and files first.
   go run ./cmd/dualmeter service install

   # Explicitly install and start it.
   go run ./cmd/dualmeter service install --apply
   ```

   The managed binary is stored under `~/Library/Application Support/dualmeter/bin`,
   its user LaunchAgent is `~/Library/LaunchAgents/local.dualmeter.bridge.plist`,
   and logs are stored privately under `~/Library/Application Support/dualmeter/logs`.
   Re-run the applied command after building a new bridge version. Check it at
   any time with `go run ./cmd/dualmeter service status`.

   For a temporary foreground run instead, use `go run ./cmd/dualmeter`.

4. Test the protected endpoint:

   ```sh
   curl -H "Authorization: Bearer YOUR_DISPLAY_TOKEN" \
     http://127.0.0.1:8787/api/v1/dashboard
   ```

The bridge polls Claude and Codex on startup and at `refresh_seconds`.
Failing sources preserve their last good metrics and mark them stale rather
than replacing them with zeroes.

On macOS, DualMeter reads the existing Claude Code session from the Keychain.
When its access token expires, the bridge renews it using the session's
existing refresh token and writes the rotated credentials back to that same
Keychain record. A manual `claude auth login` is only needed if the refresh
token itself has expired or been revoked. Provider credentials never enter the
DualMeter config, device, or logs.

Codex reports whichever rate-limit windows apply to the current account. The
bridge uses each window's reported duration, so a weekly-only response fills
the weekly card and leaves the 5-hour card unavailable rather than guessing.

### Activity events

Hooks and integrations can update the displayed work state without waiting for
the next provider usage poll:

```sh
curl -X POST http://127.0.0.1:8787/api/v1/events/codex \
  -H "Authorization: Bearer YOUR_DISPLAY_TOKEN" \
  -H 'Content-Type: application/json' \
  --data '{"state":"working","detail":"editing","ttl_seconds":90}'
```

The valid states are `sleep`, `idle`, `thinking`, `working`, `attention`,
`completed`, `limited`, `error`, and `offline`. Higher-priority states override
lower-priority events until their TTL expires.

### Opt-in Claude Code and Codex hooks

DualMeter can install user-wide lifecycle hooks that report `THINKING`,
`WORKING`, `NEEDS YOU`, short-lived `ERROR`, and `DONE` states. Installation is
always a preview first and changes neither a project repository nor the device.
The bridge token stays in the owner-only DualMeter configuration; it is never
written to a Claude or Codex settings file.

```sh
# Preview the exact local integration; this writes nothing.
go run ./cmd/dualmeter hooks install claude
go run ./cmd/dualmeter hooks install codex

# Explicitly install one provider's user-wide hooks.
go run ./cmd/dualmeter hooks install claude --apply
go run ./cmd/dualmeter hooks install codex --apply

# Inspect or remove only DualMeter's own hook entries.
go run ./cmd/dualmeter hooks status
go run ./cmd/dualmeter hooks uninstall claude
go run ./cmd/dualmeter hooks uninstall claude --apply
```

The Claude installer merges only its entries into `~/.claude/settings.json`.
The Codex installer merges only its entries into `~/.codex/hooks.json`; after
installing, use Codex's `/hooks` command to review and trust the new local
command hooks. Both installers create a timestamped backup before an applied
change and use a local owner-only helper so no credential appears in provider
settings, environment files, or command arguments.

### Claude Desktop Cowork

Claude Code hooks do not run in ordinary Claude Desktop Chat. For Cowork,
DualMeter includes a local plugin that uses the same private helper and emits
only fixed status words—never prompts, files, or tool output. Package and
upload it from the Cowork **Customize** screen:

```sh
mkdir -p dist
cd plugins/dualmeter-claude-cowork
zip -r ../../dist/dualmeter-claude-cowork.zip .
```

See [plugins/dualmeter-claude-cowork](plugins/dualmeter-claude-cowork) for the
installation steps and exact privacy boundary. Cowork currently provides the
supported prompt, tool, and completion hooks; Claude Code remains the source
for approval and error states.

## Firmware

The CYD source is in [firmware/cyd](firmware/cyd). It is purposefully a small
direct-draw client for the first hardware proof; it reads the shared HTTP
contract, stores the bridge address/token in device preferences, and uses a
WiFiManager portal on first setup.

```sh
cd firmware
pio run -e cyd_2432s028r
pio run -e cyd_2432s028r -t upload
```

The desk build in these photos uses the optional
[CYD Desk Buddy enclosure](https://makerworld.com/en/models/2787810-cyd-desk-buddy-for-bambu-lab-home-assistant).
Any compatible CYD enclosure will work.

The experimental Waveshare ESP32-C6-Touch-AMOLED-2.16 target covers its CO5300
QSPI display, CST9220 touch controller, AXP2101 power rails, 16 MB flash layout,
and shared I²C peripherals, but it has not completed a clean public build and
physical hardware validation. See
[firmware/waveshare-c6/README.md](firmware/waveshare-c6/README.md).

## Verification

```sh
go test ./...
go vet ./...
```

Use `go run ./cmd/dualmeter --demo` to inspect the complete payload without
provider credentials.

## Generic event helper

`scripts/post-event` remains available for a custom integration. It sends no
usage data and needs the local bridge URL and display token in its environment.
Prefer the opt-in installer above for Claude Code and Codex: its private helper
reads the existing DualMeter configuration at runtime instead of placing the
display token in an agent configuration file.

## License

DualMeter is available under the [MIT License](LICENSE).

## TODO

Community contributions are welcome for the remaining platform work:

- [ ] Restore a clean PlatformIO build for the experimental Waveshare
  ESP32-C6-Touch-AMOLED-2.16 target.
- [ ] Flash the Waveshare C6 target and validate its display, touch, Wi-Fi, and
  power-management behavior on physical hardware.
- [ ] Revisit restrained, optional activity animation on the C6 only if its
  display and rendering headroom make animation appropriate.
- [ ] Live-test install, upgrade, service recovery, and uninstall on a native
  Linux host.
- [ ] Live-test install, upgrade, service recovery, and uninstall on a native
  Windows host.
