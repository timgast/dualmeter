# Dashboard protocol

`GET /api/v1/dashboard` returns a `Dashboard` document. All percentages mean
**percent used**, never percent remaining. Epoch times are UTC seconds; devices
calculate their own countdowns between bridge refreshes. The optional
`timezone_offset_seconds` is the bridge's current local UTC offset. It lets a
display apply its quiet-hours setting in the owner's local time without storing
a provider credential or contacting a time service.

```json
{
  "schema": 1,
  "generated_at": 1785199800,
  "timezone_offset_seconds": -18000,
  "providers": {
    "claude": {
      "health": "ok",
      "status": "working",
      "status_detail": "tool",
      "updated_at": 1785199795,
      "session": {"available": true, "used_percent": 63, "resets_at": 1785205800},
      "weekly": {"available": true, "used_percent": 41, "resets_at": 1785600000},
      "fable": {"available": false}
    },
    "codex": {
      "health": "ok",
      "status": "idle",
      "updated_at": 1785199793,
      "session": {"available": true, "used_percent": 27, "resets_at": 1785210600},
      "weekly": {"available": true, "used_percent": 54, "resets_at": 1785800000},
      "banked_resets": {"available": false}
    }
  }
}
```

`health` is one of `ok`, `stale`, `error`, or `unavailable`. An unavailable
optional metric must be shown as `N/A`, not as zero.

## Endpoints

| Method | Path | Auth | Purpose |
| --- | --- | --- | --- |
| `GET` | `/healthz` | no | Liveness only |
| `GET` | `/api/v1/dashboard` | yes | Display snapshot |
| `POST` | `/api/v1/events/{claude|codex}` | yes | Set an activity event |

Authenticate with `Authorization: Bearer <access_token>` or
`X-DualMeter-Token: <access_token>`.
