# CYD firmware

This is the first DualMeter hardware target: the common ESP32-2432S028R
(`CYD`) with a 320×240 landscape ILI9341 display.

On first boot, or when the bridge configuration is missing, the device creates
the `DualMeter Setup` captive portal. Configure:

- Wi-Fi credentials
- `Bridge URL`, for example `http://192.168.1.50:8787`
- The same display access token configured in the bridge
- `Invert display colors` — enabled by default for this CYD, but saved as a
  device setting so it can be turned off for panels that render normally.

The firmware stores only this device token, bridge URL, and display preference
in ESP32 Preferences; it never stores Claude or OpenAI credentials. Reset Wi-Fi
settings through the WiFiManager portal reset action when changing networks,
bridges, or the display-inversion setting.

The CYD always boots back to the dashboard. Touch navigation uses the board's
dedicated XPT2046 controller SPI bus (not the display bus) and starts with a
safe fixed mapping adapted for this landscape UI. The footer exposes
**Overview**, **Activity**, and **System** touch targets. Tap either provider
card or activity pane for its detail screen. The System screen stores
brightness and optional local-time quiet hours; quiet mode only dims the
backlight and never stops bridge or Wi-Fi refreshes.

To change the display setting later without resetting Wi-Fi, wait for DualMeter
to start and hold the board's **BOOT** button for two seconds, then release.
This reopens the setup portal and preserves the saved Wi-Fi network. To tune
touch alignment, keep holding to four seconds and release; tap and briefly hold
each of the four targets. The existing mapping remains in use until all four
samples pass validation and are saved. During calibration, hold **BOOT** for
two seconds to cancel without changing the mapping. Do not hold BOOT while
pressing reset or powering on: that is the ESP32 serial-download gesture.

Build from the `firmware` directory:

```sh
pio run -e cyd_2432s028r
pio run -e cyd_2432s028r -t upload --upload-port /dev/cu.usbserial-XXXX
```

The UI is direct-draw and redraws only changed overview cards or touch-driven
screen transitions, avoiding the periodic full-screen flash on the CYD.
