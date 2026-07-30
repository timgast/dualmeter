#include <Arduino.h>
#include <ArduinoJson.h>
#include <Arduino_GFX_Library.h>
#include <HTTPClient.h>
#include <Preferences.h>
#include <SensorQMI8658.hpp>
#include <TouchDrvCSTXXX.hpp>
#include <WiFi.h>
#include <WiFiManager.h>
#include <Wire.h>
#include <XPowersLib.h>

#include "provider_marks.h"

namespace {

constexpr uint16_t kWidth = 480;
constexpr uint16_t kHeight = 480;
constexpr int kI2CSDA = 8;
constexpr int kI2CSCL = 7;
constexpr int kTouchReset = 11;
constexpr int kTouchInterrupt = 5;
constexpr uint8_t kTouchAddress = 0x5A;
constexpr uint8_t kPmuAddress = 0x34;
constexpr uint8_t kRTCAddress = 0x51;
constexpr uint32_t kRefreshMs = 10000;
constexpr uint32_t kWiFiReconnectMs = 10000;
constexpr uint32_t kBrightnessCheckMs = 30000;
constexpr uint32_t kTouchDebounceMs = 180;
constexpr uint8_t kMinimumBrightness = 35;
constexpr uint8_t kDefaultBrightness = 200;
constexpr int kNavY = 430;
constexpr int kNavHeight = 36;

constexpr uint16_t rgb565(uint8_t red, uint8_t green, uint8_t blue) {
  return (static_cast<uint16_t>(red & 0xF8) << 8) |
      (static_cast<uint16_t>(green & 0xFC) << 3) |
      (blue >> 3);
}

constexpr uint16_t kCanvas = 0x0862;
constexpr uint16_t kPanel = 0x10C4;
constexpr uint16_t kPanelInset = 0x08A3;
constexpr uint16_t kTrack = 0x31A6;
constexpr uint16_t kText = 0xEF7D;
constexpr uint16_t kMuted = 0x9CD3;
constexpr uint16_t kClaude = rgb565(0xD8, 0x6A, 0x4A);
constexpr uint16_t kCodex = rgb565(0x6C, 0x63, 0xFF);
constexpr uint16_t kHealthy = rgb565(0x55, 0xC2, 0xA3);
constexpr uint16_t kWarning = rgb565(0xF4, 0xB8, 0x60);
constexpr uint16_t kError = rgb565(0xE8, 0x5D, 0x75);
constexpr uint16_t kOffline = rgb565(0x68, 0x71, 0x7D);

enum class Screen : uint8_t {
  Overview,
  Activity,
  ProviderDetail,
  System,
};

struct UsageWindow {
  bool available = false;
  int usedPercent = 0;
  int64_t resetsAt = 0;
};

struct ProviderCard {
  char health[16] = "unavailable";
  char status[16] = "offline";
  char detail[24] = "";
  int64_t updatedAt = 0;
  UsageWindow session;
  UsageWindow weekly;
  bool resetsAvailable = false;
  int bankedResets = 0;
};

Arduino_DataBus* displayBus = nullptr;
Arduino_CO5300* display = nullptr;
Preferences preferences;
XPowersPMU pmu;
SensorQMI8658 imu;
TouchDrvCST92xx touch;
ProviderCard claude;
ProviderCard codex;
String bridgeURL;
String accessToken;
Screen screen = Screen::Overview;
bool selectedClaude = true;
uint32_t lastRefresh = 0;
uint32_t lastWiFiReconnectAttempt = 0;
uint32_t lastBrightnessCheck = 0;
uint32_t lastTouchAt = 0;
uint32_t lastSyncMillis = 0;
int64_t syncedEpoch = 0;
int32_t timezoneOffsetSeconds = 0;
uint8_t brightness = kDefaultBrightness;
int quietStartHour = -1;
int quietEndHour = -1;
bool bridgeReady = false;
bool touchReady = false;
bool imuReady = false;
bool rtcPresent = false;
volatile bool touchInterrupt = false;

void IRAM_ATTR onTouchInterrupt() { touchInterrupt = true; }

void copyText(char* destination, size_t size, const char* source) {
  strlcpy(destination, source == nullptr ? "" : source, size);
}

String upper(const char* value) {
  String text(value == nullptr ? "" : value);
  text.toUpperCase();
  return text;
}

void drawText(const String& text, int16_t x, int16_t y, uint16_t color, uint8_t size = 1) {
  display->setTextSize(size);
  display->setTextColor(color);
  display->setCursor(x, y);
  display->print(text);
}

void drawCentered(const String& text, int x, int y, int width, uint16_t color, uint8_t size = 1) {
  int textWidth = static_cast<int>(text.length()) * 6 * size;
  drawText(text, x + max(0, (width - textWidth) / 2), y, color, size);
}

bool loadBridgeConfig() {
  preferences.begin("dualmeter", false);
  bridgeURL = preferences.isKey("bridge_url") ? preferences.getString("bridge_url", "") : "";
  accessToken = preferences.isKey("access_token") ? preferences.getString("access_token", "") : "";
  preferences.end();
  return bridgeURL.length() > 0 && accessToken.length() > 0;
}

void loadDisplaySettings() {
  preferences.begin("dualmeter", false);
  brightness = constrain(preferences.getUChar("brightness", kDefaultBrightness), kMinimumBrightness, 255);
  quietStartHour = preferences.getInt("quiet_start", -1);
  quietEndHour = preferences.getInt("quiet_end", -1);
  preferences.end();
  if (quietStartHour < 0 || quietStartHour > 23 || quietEndHour < 0 || quietEndHour > 23 || quietStartHour == quietEndHour) {
    quietStartHour = -1;
    quietEndHour = -1;
  }
}

void saveDisplaySettings() {
  preferences.begin("dualmeter", false);
  preferences.putUChar("brightness", brightness);
  preferences.putInt("quiet_start", quietStartHour);
  preferences.putInt("quiet_end", quietEndHour);
  preferences.end();
}

int64_t displayNow() {
  return syncedEpoch == 0 ? 0 : syncedEpoch + static_cast<int64_t>((millis() - lastSyncMillis) / 1000);
}

bool quietHoursEnabled() {
  return quietStartHour >= 0 && quietEndHour >= 0 && quietStartHour != quietEndHour;
}

bool quietHoursActive() {
  if (!quietHoursEnabled()) return false;
  int64_t now = displayNow();
  if (now == 0) return false;
  int64_t secondOfDay = (now + timezoneOffsetSeconds) % 86400;
  if (secondOfDay < 0) secondOfDay += 86400;
  int hour = static_cast<int>(secondOfDay / 3600);
  if (quietStartHour < quietEndHour) return hour >= quietStartHour && hour < quietEndHour;
  return hour >= quietStartHour || hour < quietEndHour;
}

uint8_t effectiveBrightness() {
  return quietHoursActive() ? min(brightness, kMinimumBrightness) : brightness;
}

void applyBrightness() {
  if (display != nullptr) display->setBrightness(effectiveBrightness());
}

String hourLabel(int hour) {
  return (hour < 10 ? "0" : "") + String(hour) + ":00";
}

String quietHoursLabel() {
  return quietHoursEnabled() ? hourLabel(quietStartHour) + "-" + hourLabel(quietEndHour) : "OFF";
}

void renderSetupHint() {
  display->fillScreen(kCanvas);
  drawText("DUALMETER SETUP", 96, 100, kText, 2);
  drawText("1. Join Wi-Fi: DualMeter Setup", 112, 180, kMuted, 1);
  drawText("2. Open: 192.168.4.1", 132, 210, kMuted, 1);
  drawText("3. Bridge URL:", 132, 260, kText, 1);
  drawText("http://YOUR-MAC-IP:8787", 92, 290, kClaude, 1);
  drawText("Use your Mac IP, never localhost.", 78, 350, kMuted, 1);
}

bool configureBridge() {
  char urlBuffer[128];
  char tokenBuffer[96];
  strlcpy(urlBuffer, bridgeURL.c_str(), sizeof(urlBuffer));
  strlcpy(tokenBuffer, accessToken.c_str(), sizeof(tokenBuffer));

  WiFiManager manager;
  manager.setConfigPortalTimeout(180);
  manager.setTitle("DualMeter Setup");
  const char* portalMenu[] = {"wifi", "param", "info", "sep", "restart", "exit"};
  manager.setMenu(portalMenu, 6);
  WiFiManagerParameter bridgeParameter(
      "bridge_url", "Bridge URL", urlBuffer, sizeof(urlBuffer),
      "placeholder=\"http://YOUR-MAC-IP:8787\" type=\"url\"");
  WiFiManagerParameter tokenParameter("access_token", "Display access token", tokenBuffer, sizeof(tokenBuffer));
  manager.addParameter(&bridgeParameter);
  manager.addParameter(&tokenParameter);
  renderSetupHint();
  bool hasBridgeConfig = bridgeURL.length() > 0 && accessToken.length() > 0;
  bool connected = hasBridgeConfig ? manager.autoConnect("DualMeter Setup") : manager.startConfigPortal("DualMeter Setup");
  if (!connected) return false;
  bridgeURL = bridgeParameter.getValue();
  accessToken = tokenParameter.getValue();
  if (bridgeURL.length() == 0 || accessToken.length() == 0) return false;
  preferences.begin("dualmeter", false);
  preferences.putString("bridge_url", bridgeURL);
  preferences.putString("access_token", accessToken);
  preferences.end();
  WiFi.setAutoReconnect(true);
  return true;
}

void serviceWiFiRecovery() {
  if (WiFi.status() == WL_CONNECTED || millis() - lastWiFiReconnectAttempt < kWiFiReconnectMs) return;
  lastWiFiReconnectAttempt = millis();
  WiFi.reconnect();
}

void initializePower() {
  Wire.begin(kI2CSDA, kI2CSCL);
  if (!pmu.begin(Wire, kPmuAddress, kI2CSDA, kI2CSCL)) {
    Serial.println("AXP2101 unavailable");
    return;
  }
  pmu.setALDO1Voltage(3300);
  pmu.setALDO2Voltage(3300);
  pmu.setALDO3Voltage(3300);
  pmu.setALDO4Voltage(3300);
  pmu.enableALDO1();
  pmu.enableALDO2();
  pmu.enableALDO4();
  pmu.enableALDO3();
  delay(100);
  pmu.disableALDO3();
  delay(100);
  pmu.enableALDO3();
  delay(100);
}

void initializeDisplay() {
  displayBus = new Arduino_ESP32QSPI(15, 0, 1, 2, 3, 4);
  display = new Arduino_CO5300(displayBus, GFX_NOT_DEFINED, 0, kWidth, kHeight, 0, 0, 0, 0);
  display->begin();
  displayBus->beginWrite();
  displayBus->writeC8D8(0xFE, 0x20);
  displayBus->writeC8D8(0x19, 0x10);
  displayBus->writeC8D8(0x1C, 0xA0);
  displayBus->writeC8D8(0xFE, 0x00);
  displayBus->endWrite();
  display->setBrightness(kDefaultBrightness);
  display->fillScreen(kCanvas);
}

void initializePeripherals() {
  Wire.beginTransmission(kRTCAddress);
  rtcPresent = Wire.endTransmission() == 0;
  imuReady = imu.begin(Wire, QMI8658_L_SLAVE_ADDRESS, kI2CSDA, kI2CSCL);
  touch.setPins(kTouchReset, kTouchInterrupt);
  touchReady = touch.begin(Wire, kTouchAddress, kI2CSDA, kI2CSCL);
  if (touchReady) {
    touch.setMaxCoordinates(kWidth, kHeight);
    touch.setSwapXY(false);
    touch.setMirrorXY(false, false);
    pinMode(kTouchInterrupt, INPUT_PULLUP);
    attachInterrupt(kTouchInterrupt, onTouchInterrupt, FALLING);
  }
}

UsageWindow parseWindow(JsonObject object) {
  UsageWindow result;
  result.available = object["available"] | false;
  result.usedPercent = constrain(object["used_percent"] | 0, 0, 100);
  result.resetsAt = object["resets_at"] | static_cast<int64_t>(0);
  return result;
}

void parseProvider(JsonObject object, ProviderCard& card, bool isClaude) {
  copyText(card.health, sizeof(card.health), object["health"] | "unavailable");
  copyText(card.status, sizeof(card.status), object["status"] | "offline");
  copyText(card.detail, sizeof(card.detail), object["status_detail"] | "");
  card.updatedAt = object["updated_at"] | static_cast<int64_t>(0);
  card.session = parseWindow(object["session"].as<JsonObject>());
  card.weekly = parseWindow(object["weekly"].as<JsonObject>());
  if (!isClaude) {
    JsonObject resets = object["banked_resets"].as<JsonObject>();
    card.resetsAvailable = resets["available"] | false;
    card.bankedResets = max(0, resets["count"] | 0);
  }
}

bool fetchDashboard() {
  if (WiFi.status() != WL_CONNECTED) {
    serviceWiFiRecovery();
    bridgeReady = false;
    return false;
  }
  HTTPClient request;
  if (!request.begin(bridgeURL + "/api/v1/dashboard")) {
    bridgeReady = false;
    return false;
  }
  request.setTimeout(5000);
  request.addHeader("Authorization", "Bearer " + accessToken);
  int status = request.GET();
  if (status != HTTP_CODE_OK) {
    request.end();
    bridgeReady = false;
    return false;
  }
  JsonDocument document;
  DeserializationError error = deserializeJson(document, request.getStream());
  request.end();
  if (error) {
    bridgeReady = false;
    return false;
  }
  JsonObject providers = document["providers"].as<JsonObject>();
  parseProvider(providers["claude"].as<JsonObject>(), claude, true);
  parseProvider(providers["codex"].as<JsonObject>(), codex, false);
  syncedEpoch = document["generated_at"] | static_cast<int64_t>(0);
  timezoneOffsetSeconds = document["timezone_offset_seconds"] | 0;
  lastSyncMillis = millis();
  bridgeReady = true;
  applyBrightness();
  return true;
}

String countdown(int64_t resetAt) {
  int64_t now = displayNow();
  if (resetAt == 0 || now == 0) return "--";
  int64_t remaining = max(static_cast<int64_t>(0), resetAt - now);
  int hours = static_cast<int>(remaining / 3600);
  int minutes = static_cast<int>((remaining % 3600) / 60);
  return hours >= 24 ? String(hours / 24) + "d " + String(hours % 24) + "h" : String(hours) + "h " + String(minutes) + "m";
}

String ageLabel(int64_t updatedAt) {
  int64_t now = displayNow();
  if (now == 0 || updatedAt == 0) return "NO SOURCE DATA";
  int64_t age = max(static_cast<int64_t>(0), now - updatedAt);
  if (age < 60) return String(age) + "s AGO";
  if (age < 3600) return String(age / 60) + "m AGO";
  return String(age / 3600) + "h AGO";
}

uint16_t providerColor(const ProviderCard& card, uint16_t baseColor) {
  if (strcmp(card.health, "error") == 0 || strcmp(card.health, "unavailable") == 0 ||
      strcmp(card.status, "error") == 0 || strcmp(card.status, "offline") == 0) return kError;
  if (strcmp(card.health, "stale") == 0 || strcmp(card.status, "limited") == 0 ||
      strcmp(card.status, "attention") == 0) return kWarning;
  if (strcmp(card.status, "completed") == 0) return kHealthy;
  return baseColor;
}

String providerStateLabel(const ProviderCard& card) {
  if (strcmp(card.health, "stale") == 0) return "STALE";
  if (strcmp(card.health, "error") == 0 || strcmp(card.status, "error") == 0) return "ERROR";
  if (strcmp(card.health, "unavailable") == 0) return "NO DATA";
  if (strcmp(card.status, "offline") == 0) return "OFFLINE";
  return upper(card.status);
}

void drawUsage(int x, int y, int width, const char* label, const UsageWindow& usage, uint16_t color) {
  drawText(label, x, y, kMuted);
  drawText(usage.available ? String(usage.usedPercent) + "%" : "--", x + width - 44, y - 4, kText, 2);
  display->fillRoundRect(x, y + 16, width, 10, 5, kTrack);
  if (usage.available) {
    int fill = width * usage.usedPercent / 100;
    if (fill > 0) display->fillRoundRect(x, y + 16, max(10, fill), 10, 5, color);
  }
  drawText(usage.available ? String("resets ") + countdown(usage.resetsAt) : "no source data", x, y + 31, kMuted);
}

void drawButton(int x, int y, int width, int height, const String& label, bool emphasized = false) {
  uint16_t fill = emphasized ? kTrack : kPanelInset;
  uint16_t border = emphasized ? kText : kTrack;
  display->fillRoundRect(x, y, width, height, 8, fill);
  display->drawRoundRect(x, y, width, height, 8, border);
  drawCentered(label, x, y + (height - 8) / 2, width, emphasized ? kText : kMuted);
}

void drawNavigation(Screen active) {
  const int x = 24;
  const int width = 432;
  const int segment = width / 3;
  display->fillRoundRect(x, kNavY, width, kNavHeight, 10, kPanel);
  const char* labels[] = {"OVERVIEW", "ACTIVITY", "SYSTEM"};
  Screen destinations[] = {Screen::Overview, Screen::Activity, Screen::System};
  for (int index = 0; index < 3; ++index) {
    bool selected = active == destinations[index] || (active == Screen::ProviderDetail && index == 0);
    int segmentX = x + index * segment;
    if (selected) display->fillRoundRect(segmentX + 2, kNavY + 2, segment - 4, kNavHeight - 4, 8, kPanelInset);
    drawCentered(labels[index], segmentX, kNavY + 13, segment, selected ? kText : kMuted);
  }
}

void drawCard(int y, const char* name, const ProviderCard& card, uint16_t baseColor, bool isClaude) {
  uint16_t color = providerColor(card, baseColor);
  display->fillRoundRect(24, y, 432, 164, 18, kPanel);
  display->drawRoundRect(24, y, 432, 164, 18, kTrack);
  drawText(name, 48, y + 16, baseColor, 2);
  drawText(providerStateLabel(card), 48, y + 42, color);
  dualmeter::marks::drawProviderMark(*display, 394, y + 17, baseColor, isClaude, 2);
  if (!isClaude) {
    drawText(card.resetsAvailable ? String("RESETS ") + card.bankedResets : "RESETS --", 272, y + 44, kMuted);
  }
  drawUsage(48, y + 64, 360, "SESSION", card.session, color);
  drawUsage(48, y + 113, 360, "WEEKLY", card.weekly, color);
}

void renderOverview() {
  display->fillScreen(kCanvas);
  drawText("DUALMETER", 28, 20, kText, 2);
  display->fillCircle(394, 29, 5, bridgeReady ? kHealthy : kError);
  drawText(bridgeReady ? "LIVE" : "OFFLINE", 408, 23, bridgeReady ? kHealthy : kError);
  drawCard(64, "CLAUDE", claude, kClaude, true);
  drawCard(244, "CODEX", codex, kCodex, false);
  drawNavigation(Screen::Overview);
}

void drawActivityPane(int x, const char* name, const ProviderCard& card, uint16_t baseColor, bool isClaude) {
  uint16_t color = providerColor(card, baseColor);
  display->fillRoundRect(x, 66, 204, 332, 18, kPanel);
  drawText(name, x + 18, 84, baseColor, 2);
  dualmeter::marks::drawProviderMark(*display, x + 138, 86, baseColor, isClaude, 2);
  display->fillCircle(x + 22, 132, 5, color);
  drawText(providerStateLabel(card), x + 36, 126, color);
  drawText(card.detail[0] == '\0' ? "no active detail" : upper(card.detail), x + 18, 160, kMuted);
  display->drawFastHLine(x + 18, 190, 168, kTrack);
  drawText("SESSION", x + 18, 210, kMuted);
  drawText(card.session.available ? String(card.session.usedPercent) + "%" : "--", x + 18, 230, kText, 3);
  drawText(card.session.available ? String("resets ") + countdown(card.session.resetsAt) : "no source data", x + 18, 264, kMuted);
  drawText("LAST SOURCE", x + 18, 304, kMuted);
  drawText(ageLabel(card.updatedAt), x + 18, 324, color);
  drawText("TAP FOR DETAILS", x + 18, 366, kMuted);
}

void renderActivity() {
  display->fillScreen(kCanvas);
  drawText("ACTIVITY", 28, 20, kText, 2);
  drawActivityPane(24, "CLAUDE", claude, kClaude, true);
  drawActivityPane(252, "CODEX", codex, kCodex, false);
  drawNavigation(Screen::Activity);
}

void renderProviderDetail() {
  const ProviderCard& card = selectedClaude ? claude : codex;
  const char* name = selectedClaude ? "CLAUDE" : "CODEX";
  uint16_t baseColor = selectedClaude ? kClaude : kCodex;
  uint16_t color = providerColor(card, baseColor);
  display->fillScreen(kCanvas);
  drawButton(24, 14, 110, 30, "< OVERVIEW");
  drawText(name, 164, 20, baseColor, 2);
  display->fillRoundRect(24, 62, 432, 342, 18, kPanel);
  dualmeter::marks::drawProviderMark(*display, 390, 82, baseColor, selectedClaude, 2);
  drawText(providerStateLabel(card), 52, 90, color, 2);
  drawText(card.detail[0] == '\0' ? "no active detail" : upper(card.detail), 52, 120, kMuted);
  drawText(String("SOURCE ") + ageLabel(card.updatedAt), 52, 148, kMuted);
  drawUsage(52, 188, 356, "SESSION WINDOW", card.session, color);
  drawUsage(52, 256, 356, "WEEKLY WINDOW", card.weekly, color);
  if (!selectedClaude) {
    display->fillRoundRect(52, 326, 356, 48, 12, kPanelInset);
    drawText(card.resetsAvailable ? String("BANKED RESETS  ") + card.bankedResets : "BANKED RESETS  --", 70, 344, color, 2);
  } else {
    drawText("USAGE SNAPSHOT", 52, 346, kMuted);
    drawText("ACTIVITY COMES FROM CLAUDE HOOKS", 52, 366, kMuted);
  }
  drawNavigation(Screen::ProviderDetail);
}

String syncLabel() {
  if (lastSyncMillis == 0) return "NEVER";
  return String((millis() - lastSyncMillis) / 1000) + "s AGO";
}

void renderSystem() {
  display->fillScreen(kCanvas);
  drawText("SYSTEM", 28, 20, kText, 2);
  display->fillRoundRect(24, 62, 432, 132, 18, kPanel);
  uint16_t bridgeColor = bridgeReady ? kHealthy : kError;
  display->fillCircle(52, 88, 5, bridgeColor);
  drawText(bridgeReady ? "BRIDGE LIVE" : "BRIDGE OFFLINE", 68, 82, bridgeColor, 2);
  String wifi = WiFi.status() == WL_CONNECTED ? String("WI-FI ") + WiFi.RSSI() + " dBm" : "WI-FI OFFLINE";
  drawText(wifi, 52, 122, WiFi.status() == WL_CONNECTED ? kMuted : kError);
  drawText(String("LAST SYNC ") + syncLabel(), 52, 148, kMuted);
  drawText(String("TOUCH ") + (touchReady ? "READY" : "UNAVAILABLE") + "  RTC " + (rtcPresent ? "READY" : "--"), 52, 174, kMuted);

  display->fillRoundRect(24, 214, 432, 58, 14, kPanel);
  drawText("BRIGHTNESS", 48, 226, kText);
  int percent = map(brightness, kMinimumBrightness, 255, 0, 100);
  drawText(String(percent) + "%", 166, 226, kHealthy);
  drawButton(252, 226, 64, 32, "-");
  drawButton(356, 226, 64, 32, "+");

  display->fillRoundRect(24, 286, 432, 128, 14, kPanel);
  drawText("QUIET HOURS", 48, 298, kText);
  drawButton(326, 294, 94, 28, quietHoursEnabled() ? "ON" : "OFF", quietHoursEnabled());
  drawText("DIM TO LOW BRIGHTNESS", 48, 318, kMuted);
  drawText(String("START  ") + (quietHoursEnabled() ? hourLabel(quietStartHour) : "--:--"), 48, 344, kMuted);
  drawButton(252, 334, 64, 28, "-");
  drawButton(356, 334, 64, 28, "+");
  drawText(String("END    ") + (quietHoursEnabled() ? hourLabel(quietEndHour) : "--:--"), 48, 382, kMuted);
  drawButton(252, 372, 64, 28, "-");
  drawButton(356, 372, 64, 28, "+");
  drawNavigation(Screen::System);
}

void render() {
  switch (screen) {
    case Screen::Activity:
      renderActivity();
      break;
    case Screen::ProviderDetail:
      renderProviderDetail();
      break;
    case Screen::System:
      renderSystem();
      break;
    default:
      renderOverview();
      break;
  }
}

bool navigateFromBottom(int16_t x, int16_t y) {
  if (y < kNavY) return false;
  if (x < 168) screen = Screen::Overview;
  else if (x < 312) screen = Screen::Activity;
  else screen = Screen::System;
  return true;
}

void adjustHour(int& value, int direction) {
  value = (value + direction + 24) % 24;
}

bool handleSystemTap(int16_t x, int16_t y) {
  if (y >= 214 && y < 272) {
    int next = brightness + (x < 336 ? -20 : 20);
    brightness = constrain(next, kMinimumBrightness, 255);
    saveDisplaySettings();
    applyBrightness();
    return true;
  }
  if (y >= 286 && y < 326) {
    if (quietHoursEnabled()) {
      quietStartHour = -1;
      quietEndHour = -1;
    } else {
      quietStartHour = 22;
      quietEndHour = 7;
    }
    saveDisplaySettings();
    applyBrightness();
    return true;
  }
  if (y >= 326 && y < 368 && quietHoursEnabled()) {
    adjustHour(quietStartHour, x < 336 ? -1 : 1);
    saveDisplaySettings();
    applyBrightness();
    return true;
  }
  if (y >= 368 && y < 416 && quietHoursEnabled()) {
    adjustHour(quietEndHour, x < 336 ? -1 : 1);
    saveDisplaySettings();
    applyBrightness();
    return true;
  }
  return false;
}

bool routeTap(int16_t x, int16_t y) {
  if (navigateFromBottom(x, y)) return true;
  switch (screen) {
    case Screen::Overview:
      if (y >= 64 && y < 228) {
        selectedClaude = true;
        screen = Screen::ProviderDetail;
        return true;
      }
      if (y >= 244 && y < 408) {
        selectedClaude = false;
        screen = Screen::ProviderDetail;
        return true;
      }
      return false;
    case Screen::Activity:
      if (y >= 66 && y < 398) {
        selectedClaude = x < 240;
        screen = Screen::ProviderDetail;
        return true;
      }
      return false;
    case Screen::ProviderDetail:
      if (y < 54) {
        screen = Screen::Overview;
        return true;
      }
      return false;
    case Screen::System:
      return handleSystemTap(x, y);
  }
  return false;
}

bool handleTouch() {
  if (!touchReady || !touchInterrupt) return false;
  touchInterrupt = false;
  int16_t x[5];
  int16_t y[5];
  uint8_t points = touch.getPoint(x, y, touch.getSupportTouchPoint());
  if (points == 0 || millis() - lastTouchAt < kTouchDebounceMs) return false;
  lastTouchAt = millis();
  return routeTap(x[0], y[0]);
}

}  // namespace

void setup() {
  Serial.begin(115200);
  initializePower();
  initializeDisplay();
  initializePeripherals();
  loadBridgeConfig();
  loadDisplaySettings();
  applyBrightness();
  if (!configureBridge()) bridgeReady = false;
  WiFi.setAutoReconnect(true);
  fetchDashboard();
  render();
}

void loop() {
  bool renderNeeded = false;
  serviceWiFiRecovery();
  if (millis() - lastRefresh >= kRefreshMs) {
    lastRefresh = millis();
    fetchDashboard();
    renderNeeded = true;
  }
  if (millis() - lastBrightnessCheck >= kBrightnessCheckMs) {
    lastBrightnessCheck = millis();
    applyBrightness();
  }
  if (handleTouch()) renderNeeded = true;
  if (renderNeeded) render();
  delay(20);
}
