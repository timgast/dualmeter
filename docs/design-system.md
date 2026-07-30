# DualMeter display design system

The source of truth for color is
[`shared/design_tokens.json`](../shared/design_tokens.json). Firmware converts
those RGB values to RGB565; it must not substitute a board-specific palette.
The CYD uses its panel's BGR controller order. Its saved display-inversion
preference compensates the rendered palette before toggling controller polarity,
so the physical dashboard remains dark and retains the same semantic colors in
either setting.

## Foundations

- **Canvas** frames the dashboard; **panel** is reserved for cards; **recessed**
  is used for progress tracks and optional-metric strips; **border** separates
  surfaces without becoming a provider-colored frame.
- **Primary** text communicates values and titles. **Secondary** text carries
  labels, reset timestamps, and configuration affordances.
- Warm coral identifies Claude and indigo-blue identifies Codex. Bridge health
  uses green when live and red when unreachable; amber signals a limit or stale
  reading, while slate signals unavailable provider data. Provider marks use
  their corresponding provider accent so they read as recognizable brand
  identifiers at a glance.
- Provider activity is a compact dot and uppercase state label beneath the
  card name. `THINKING` and `WORKING` use the provider accent, `DONE` green,
  `NEEDS YOU` and `LIMITED` amber, `ERROR` red, and idle/offline states slate.
  It occupies the header's unused space and must not displace usage windows,
  reset text, or the provider mark. It is intentionally static in v1.1; the
  state change itself is the signal, not a full-card animation.
- Layout uses only the 4/8/12/16/24 px spacing scale. The 320x240 CYD uses an
  8 px outer margin, 8 px card gap, and two 148 px cards.

## CYD overview

- The header gives the product name and bridge health.
- Each provider card gives the provider name, its brand mark, the rate-limit
  windows that provider actually supplies, and reset time. Claude leaves the
  unsupported Fable area empty for a calmer reading rhythm; Codex retains its
  verified reset-credit strip.
- An unavailable window uses `--` and `no source data`; it never imitates a
  zero-percent result.
- Before touch is calibrated, the footer points to the recoverable setup path:
  holding BOOT for two seconds opens the portal, whose Parameters page exposes
  a **Recalibrate touch after saving** checkbox. Calibration times out back to
  the dashboard if the controller does not respond. Once saved, the footer
  supplies neutral **Overview**, **Activity**, and **System** touch targets.
- The device may poll independently of its visual updates. An unchanged
  snapshot does not repaint the screen; changed provider data repaints only
  that provider card, and countdown text repaints only when its value changes.
  The CYD checks the local bridge every three seconds so lifecycle states feel
  responsive without a visible periodic flash.

### CYD touch screens

- Tapping a provider card or activity pane opens its provider detail view.
  `BACK` and the Overview footer target return to the baseline dashboard.
- The compact system screen distinguishes bridge loss from provider-specific
  `STALE`, `ERROR`, `OFFLINE`, and `NO DATA` states, and provides persisted
  brightness and quiet-hours controls.
- Quiet hours dim only the PWM backlight. They use the bridge's local UTC
  offset, preserving data polling and the existing recovery behavior.

## Waveshare C6 touch navigation

- The 480×480 AMOLED always reserves a compact bottom bar for **Overview**,
  **Activity**, and **System**. The selected destination is filled with the
  inset surface rather than a provider accent so navigation remains neutral.
- Tapping a provider card or activity pane opens a provider detail screen. It
  repeats the activity state and source age before its session and weekly
  windows; an explicit `< OVERVIEW` control and the bottom navigation provide
  two obvious exits.
- `STALE` is amber, `ERROR` and `OFFLINE` are red, and `NO DATA` never looks
  like zero usage. Those indicators appear in overview, activity, and detail
  contexts so an unavailable provider is distinguishable from a lost bridge.
- The system screen uses persisted brightness and quiet-hours controls. Quiet
  mode lowers the AMOLED to the minimum legible brightness based on the
  bridge's current local UTC offset; it does not disable networking or data
  refresh.
