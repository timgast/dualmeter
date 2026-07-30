# Reference-project notes

The project uses ideas, not copied implementation, from the four supplied
projects:

- **Clawdmeter:** host-owned Claude credential access, rate-limit-header
  sampling, board-specific HAL separation, and changing splash animation based
  on activity.
- **OhMyClawd:** Wi-Fi polling, persistent ESP32 bridge configuration, captive
  portal onboarding, and visible stale/offline states.
- **TokenMeter:** a single LAN bridge for multiple provider-shaped responses.
- **Codex Buddy:** local Codex app-server rate-limit reads, hook-based activity
  events, and manifest-driven character states.

The common limitation is provider usage acquisition, not display rendering.
DualMeter therefore treats each provider reader as replaceable and marks
unconfirmed extras—Fable allocation and banked Codex resets—as unavailable.
