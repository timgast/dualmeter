# Waveshare ESP32-C6-Touch-AMOLED-2.16 firmware

The `waveshare_c6_216` environment targets the confirmed 480×480 portrait
board. Its C6-specific firmware is in `firmware/waveshare-c6-216/src`.

| Peripheral | Connection |
| --- | --- |
| CO5300 AMOLED | QSPI: CS 15, CLK 0, data 1–4 |
| CST9220 touch | I²C: SDA 8, SCL 7; reset 11; interrupt 5 |
| AXP2101 / QMI8658 / PCF85063 | shared I²C bus at SDA 8, SCL 7 |
| Flash | 16 MB with dual OTA partitions |

The C6 has no PSRAM. The renderer therefore draws directly to the AMOLED and
does not allocate a full-screen framebuffer. The AXP2101 rails are initialized
before the display, including the ALDO3 reset pulse required by this panel.

Build and flash:

```sh
cd firmware
pio run -e waveshare_c6_216
pio run -e waveshare_c6_216 -t upload --upload-port /dev/cu.usbmodemXXXX
pio device monitor -e waveshare_c6_216 --port /dev/cu.usbmodemXXXX
```

On first boot, join the `DualMeter Setup` access point and set the Wi-Fi,
bridge URL, and display token. The bottom navigation bar has three screens:

- **Overview** — tap either provider card for its full usage and activity
  detail.
- **Activity** — see both provider states at a glance; tap a pane for detail.
- **System** — see bridge, Wi-Fi, sync, touch, and RTC state; adjust persisted
  brightness and optional quiet hours.

Quiet hours dim the panel to its lowest legible brightness while active. Their
hours follow the bridge's current local UTC offset, which is included in the
dashboard response, so they remain local to the owner rather than UTC. The C6
also reattempts a saved Wi-Fi network in the background after an interruption.

The KEY/BOOT button behavior, IMU gesture controls, and richer animation packs
remain follow-up work.
