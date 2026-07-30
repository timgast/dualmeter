#include <Arduino.h>
#include <ArduinoJson.h>
#include <HTTPClient.h>
#include <Preferences.h>
#include <SPI.h>
#include <TFT_eSPI.h>
#include <WiFi.h>
#include <WiFiManager.h>
#include <XPT2046_Touchscreen.h>

#include "provider_marks.h"

namespace {

constexpr uint16_t rgb565(uint8_t red, uint8_t green, uint8_t blue) {
  return (static_cast<uint16_t>(red & 0xF8) << 8) |
      (static_cast<uint16_t>(green & 0xFC) << 3) |
      (blue >> 3);
}

// Semantic values mirror shared/design_tokens.json. The saved panel-inversion
// preference is compensated in the rendered palette so the dashboard remains
// dark, legible, and brand-correct in either controller polarity.
constexpr uint16_t kCanvasToken = rgb565(0x0B, 0x0E, 0x14);
constexpr uint16_t kPanelToken = rgb565(0x13, 0x19, 0x23);
constexpr uint16_t kRecessedToken = rgb565(0x10, 0x15, 0x1E);
constexpr uint16_t kBorderToken = rgb565(0x28, 0x31, 0x3D);
constexpr uint16_t kTextToken = rgb565(0xF2, 0xF5, 0xF7);
constexpr uint16_t kMutedToken = rgb565(0x8D, 0x98, 0xA7);
constexpr uint16_t kClaudeToken = rgb565(0xD8, 0x6A, 0x4A);
constexpr uint16_t kCodexToken = rgb565(0x6C, 0x63, 0xFF);
constexpr uint16_t kHealthyToken = rgb565(0x55, 0xC2, 0xA3);
constexpr uint16_t kWarningToken = rgb565(0xF4, 0xB8, 0x60);
constexpr uint16_t kCriticalToken = rgb565(0xE8, 0x5D, 0x75);
constexpr uint16_t kOfflineToken = rgb565(0x68, 0x71, 0x7D);
constexpr uint32_t kRefreshMs = 3000;
constexpr uint32_t kWiFiReconnectMs = 10000;
constexpr uint32_t kBrightnessCheckMs = 30000;
constexpr uint32_t kTouchDebounceMs = 180;
constexpr uint32_t kConfigButtonHoldMs = 2000;
constexpr uint32_t kCalibrationButtonHoldMs = 4000;
constexpr uint32_t kCalibrationSavedNoticeMs = 1200;
constexpr int kConfigButtonPin = 0;
constexpr int kTouchIrqPin = 36;
constexpr int kTouchMosiPin = 32;
constexpr int kTouchMisoPin = 39;
constexpr int kTouchClockPin = 25;
constexpr int kTouchChipSelectPin = 33;
constexpr int kBacklightChannel = 0;
constexpr int kNavigationY = 216;
constexpr uint8_t kMinimumBrightness = 30;
constexpr uint8_t kDefaultBrightness = 255;
constexpr int kTouchRawMinimum = 0;
constexpr int kTouchRawMaximum = 4095;
constexpr int kMinimumCalibrationSpan = 1000;
constexpr int kCalibrationTargetX[4] = {28, 291, 291, 28};
constexpr int kCalibrationTargetY[4] = {30, 30, 207, 207};
// Preserve the current behavior for this CYD, but make it a saved user choice.
constexpr bool kDefaultDisplayInverted = true;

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
  char detail[20] = "";
  int64_t updatedAt = 0;
  UsageWindow session;
  UsageWindow weekly;
  bool resetsAvailable = false;
  int bankedResets = 0;
};

struct TouchCalibration {
  // Raw XPT2046 values at the visible landscape edges. The display is
  // landscape while the touch controller remains in its native portrait
  // orientation, so raw Y maps to screen X and raw X maps to screen Y.
  int screenXAtLeft = 300;
  int screenXAtRight = 3900;
  int screenYAtTop = 3900;
  int screenYAtBottom = 300;
};

struct RawTouchPoint {
  int x = 0;
  int y = 0;
};

enum class TouchCalibrationState : uint8_t {
  Inactive,
  Prompt,
  Sampling,
  Saved,
  Retry,
};

TFT_eSPI tft;
SPIClass touchSPI(VSPI);
XPT2046_Touchscreen touch(kTouchChipSelectPin, kTouchIrqPin);
Preferences preferences;
ProviderCard claude;
ProviderCard codex;
String bridgeURL;
String accessToken;
Screen screen = Screen::Overview;
bool selectedClaude = true;
bool displayInverted = kDefaultDisplayInverted;
bool touchPressed = false;
TouchCalibration touchCalibration;
TouchCalibrationState touchCalibrationState = TouchCalibrationState::Inactive;
RawTouchPoint calibrationPoints[4];
uint8_t calibrationPointIndex = 0;
bool calibrationContactActive = false;
uint16_t calibrationSampleCount = 0;
int32_t calibrationSampleXTotal = 0;
int32_t calibrationSampleYTotal = 0;
uint32_t calibrationSavedAt = 0;
uint8_t brightness = kDefaultBrightness;
int quietStartHour = -1;
int quietEndHour = -1;
uint16_t kCanvas = kCanvasToken;
uint16_t kPanel = kPanelToken;
uint16_t kRecessed = kRecessedToken;
uint16_t kBorder = kBorderToken;
uint16_t kText = kTextToken;
uint16_t kMuted = kMutedToken;
uint16_t kClaude = kClaudeToken;
uint16_t kCodex = kCodexToken;
uint16_t kHealthy = kHealthyToken;
uint16_t kWarning = kWarningToken;
uint16_t kCritical = kCriticalToken;
uint16_t kOffline = kOfflineToken;
char bridgeDetail[24] = "BRIDGE UNREACHABLE";
uint32_t lastRefresh = 0;
uint32_t lastWiFiReconnectAttempt = 0;
uint32_t lastBrightnessCheck = 0;
uint32_t lastTouchAt = 0;
uint32_t lastSyncMillis = 0;
int64_t syncedEpoch = 0;
int32_t timezoneOffsetSeconds = 0;
bool bridgeReady = false;
bool fullRenderNeeded = true;
bool claudeCardDirty = false;
bool codexCardDirty = false;
String claudeSessionResetCaption;
String claudeWeeklyResetCaption;
String codexWeeklyResetCaption;
uint32_t lastResetCaptionCheck = 0;
uint32_t configButtonPressedAt = 0;
bool configButtonHandled = false;
bool configButtonHintShown = false;
bool configButtonCalibrationHintShown = false;

uint16_t panelColor(uint16_t semanticColor) {
  return displayInverted ? static_cast<uint16_t>(semanticColor ^ 0xFFFF) : semanticColor;
}

void refreshPalette() {
  kCanvas = panelColor(kCanvasToken);
  kPanel = panelColor(kPanelToken);
  kRecessed = panelColor(kRecessedToken);
  kBorder = panelColor(kBorderToken);
  kText = panelColor(kTextToken);
  kMuted = panelColor(kMutedToken);
  kClaude = panelColor(kClaudeToken);
  kCodex = panelColor(kCodexToken);
  kHealthy = panelColor(kHealthyToken);
  kWarning = panelColor(kWarningToken);
  kCritical = panelColor(kCriticalToken);
  kOffline = panelColor(kOfflineToken);
}

void applyPanelInversion() {
  refreshPalette();
  tft.invertDisplay(displayInverted);
}

void copyText(char* destination, size_t size, const char* source) {
  strlcpy(destination, source == nullptr ? "" : source, size);
}

String upper(const char* value) {
  String text(value == nullptr ? "" : value);
  text.toUpperCase();
  return text;
}

int absoluteValue(int value) {
  return value < 0 ? -value : value;
}

bool touchCalibrationIsValid(const TouchCalibration& calibration) {
  return absoluteValue(calibration.screenXAtRight - calibration.screenXAtLeft) >= kMinimumCalibrationSpan &&
      absoluteValue(calibration.screenYAtBottom - calibration.screenYAtTop) >= kMinimumCalibrationSpan &&
      calibration.screenXAtLeft >= kTouchRawMinimum - 512 && calibration.screenXAtLeft <= kTouchRawMaximum + 512 &&
      calibration.screenXAtRight >= kTouchRawMinimum - 512 && calibration.screenXAtRight <= kTouchRawMaximum + 512 &&
      calibration.screenYAtTop >= kTouchRawMinimum - 512 && calibration.screenYAtTop <= kTouchRawMaximum + 512 &&
      calibration.screenYAtBottom >= kTouchRawMinimum - 512 && calibration.screenYAtBottom <= kTouchRawMaximum + 512;
}

int rawAtScreenEdge(int rawAtFirstTarget, int rawAtSecondTarget, int firstTarget, int secondTarget, int edge) {
  return rawAtFirstTarget + ((edge - firstTarget) * (rawAtSecondTarget - rawAtFirstTarget)) /
      (secondTarget - firstTarget);
}

bool loadBridgeConfig() {
  preferences.begin("dualmeter", false);
  bridgeURL = preferences.isKey("bridge_url") ? preferences.getString("bridge_url", "") : "";
  accessToken = preferences.isKey("access_token") ? preferences.getString("access_token", "") : "";
  displayInverted = preferences.getBool("inverted", kDefaultDisplayInverted);
  brightness = constrain(preferences.getUChar("brightness", kDefaultBrightness), kMinimumBrightness, 255);
  quietStartHour = preferences.getInt("quiet_start", -1);
  quietEndHour = preferences.getInt("quiet_end", -1);
  if (preferences.getBool("touch_calibrated", false)) {
    TouchCalibration savedCalibration;
    savedCalibration.screenXAtLeft = preferences.getInt("touch_x_left", savedCalibration.screenXAtLeft);
    savedCalibration.screenXAtRight = preferences.getInt("touch_x_right", savedCalibration.screenXAtRight);
    savedCalibration.screenYAtTop = preferences.getInt("touch_y_top", savedCalibration.screenYAtTop);
    savedCalibration.screenYAtBottom = preferences.getInt("touch_y_bottom", savedCalibration.screenYAtBottom);
    if (touchCalibrationIsValid(savedCalibration)) touchCalibration = savedCalibration;
  }
  preferences.end();
  if (quietStartHour < 0 || quietStartHour > 23 || quietEndHour < 0 || quietEndHour > 23 || quietStartHour == quietEndHour) {
    quietStartHour = -1;
    quietEndHour = -1;
  }
  return bridgeURL.length() > 0 && accessToken.length() > 0;
}

void saveBridgeConfig() {
  preferences.begin("dualmeter", false);
  preferences.putString("bridge_url", bridgeURL);
  preferences.putString("access_token", accessToken);
  preferences.putBool("inverted", displayInverted);
  preferences.end();
}

void saveDisplaySettings() {
  preferences.begin("dualmeter", false);
  preferences.putUChar("brightness", brightness);
  preferences.putInt("quiet_start", quietStartHour);
  preferences.putInt("quiet_end", quietEndHour);
  preferences.end();
}

void saveTouchCalibration() {
  preferences.begin("dualmeter", false);
  preferences.putInt("touch_x_left", touchCalibration.screenXAtLeft);
  preferences.putInt("touch_x_right", touchCalibration.screenXAtRight);
  preferences.putInt("touch_y_top", touchCalibration.screenYAtTop);
  preferences.putInt("touch_y_bottom", touchCalibration.screenYAtBottom);
  preferences.putBool("touch_calibrated", true);
  preferences.end();
}

bool quietHoursEnabled() {
  return quietStartHour >= 0 && quietEndHour >= 0 && quietStartHour != quietEndHour;
}

int64_t displayNow() {
  if (syncedEpoch == 0) return 0;
  return syncedEpoch + static_cast<int64_t>((millis() - lastSyncMillis) / 1000);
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
  ledcWrite(kBacklightChannel, effectiveBrightness());
}

String hourLabel(int hour) {
  return (hour < 10 ? "0" : "") + String(hour) + ":00";
}

String quietHoursLabel() {
  return quietHoursEnabled() ? hourLabel(quietStartHour) + "-" + hourLabel(quietEndHour) : "OFF";
}

void renderSetupHint() {
  tft.fillScreen(kCanvas);
  tft.fillRect(0, 0, 320, 3, kClaude);
  tft.setTextColor(kText, kCanvas);
  tft.drawString("DUALMETER", 10, 12, 2);
  tft.setTextColor(kClaude, kCanvas);
  tft.drawString("SETUP", 10, 38, 2);
  tft.fillRoundRect(10, 68, 300, 112, 10, kPanel);
  tft.drawRoundRect(10, 68, 300, 112, 10, kBorder);
  tft.setTextColor(kText, kPanel);
  tft.drawString("1  Join Wi-Fi: DualMeter Setup", 22, 84, 1);
  tft.drawString("2  Open: 192.168.4.1", 22, 108, 1);
  tft.drawString("3  PARAMETERS > Bridge URL", 22, 132, 1);
  tft.setTextColor(kMuted, kPanel);
  tft.drawString("http://YOUR-MAC-IP:8787", 22, 154, 1);
  tft.setTextColor(kMuted, kCanvas);
  tft.drawCentreString("Use your Mac IP, never localhost.", 160, 202, 1);
  tft.drawCentreString("BOOT: 2s SETUP / 4s CALIBRATE", 160, 218, 1);
  Serial.println("Displaying DualMeter setup instructions");
}

void renderSetupHoldHint() {
  tft.fillRoundRect(28, 82, 264, 76, 10, kPanel);
  tft.drawRoundRect(28, 82, 264, 76, 10, kClaude);
  tft.setTextColor(kText, kPanel);
  tft.drawCentreString("RELEASE: SETUP", 160, 100, 2);
  tft.setTextColor(kMuted, kPanel);
  tft.drawCentreString("KEEP HOLDING: CALIBRATE", 160, 130, 1);
}

void renderCalibrationHoldHint() {
  tft.fillRoundRect(28, 82, 264, 76, 10, kPanel);
  tft.drawRoundRect(28, 82, 264, 76, 10, kWarning);
  tft.setTextColor(kWarning, kPanel);
  tft.drawCentreString("RELEASE: CALIBRATE", 160, 100, 2);
  tft.setTextColor(kMuted, kPanel);
  tft.drawCentreString("4-POINT TOUCH ALIGNMENT", 160, 130, 1);
}

void serviceWiFiRecovery() {
  if (WiFi.status() == WL_CONNECTED || millis() - lastWiFiReconnectAttempt < kWiFiReconnectMs) return;
  lastWiFiReconnectAttempt = millis();
  WiFi.reconnect();
}

bool configureBridge(bool forcePortal = false) {
  char urlBuffer[128];
  char tokenBuffer[96];
  strlcpy(urlBuffer, bridgeURL.c_str(), sizeof(urlBuffer));
  strlcpy(tokenBuffer, accessToken.c_str(), sizeof(tokenBuffer));
  WiFiManager manager;
  bool parametersSaved = false;
  manager.setConfigPortalTimeout(180);
  manager.setTitle("DualMeter Setup");
  const char* portalMenu[] = {"wifi", "param", "info", "sep", "restart", "exit"};
  manager.setMenu(portalMenu, 6);
  WiFiManagerParameter bridgeParameter(
      "bridge_url", "Bridge URL", urlBuffer, sizeof(urlBuffer),
      "placeholder=\"http://YOUR-MAC-IP:8787\" type=\"url\"");
  WiFiManagerParameter tokenParameter("access_token", "Display access token", tokenBuffer, sizeof(tokenBuffer));
  WiFiManagerParameter inversionParameter(
      "display_inverted", "Invert display colors", "1", 2,
      displayInverted ? "type=\"checkbox\" checked" : "type=\"checkbox\"", WFM_LABEL_AFTER);
  manager.addParameter(&bridgeParameter);
  manager.addParameter(&tokenParameter);
  manager.addParameter(&inversionParameter);
  manager.setSaveParamsCallback([&]() { parametersSaved = true; });

  renderSetupHint();
  bool hasBridgeConfig = bridgeURL.length() > 0 && accessToken.length() > 0;
  bool portalRequested = forcePortal || !hasBridgeConfig;
  bool connected = !portalRequested
      ? manager.autoConnect("DualMeter Setup")
      : manager.startConfigPortal("DualMeter Setup");
  // WiFiManager's Parameters Save action deliberately leaves the portal open.
  // Once the user selects Exit, it reports false even though the current STA
  // connection is still usable; accept that path only when parameters were saved.
  if (!connected && !(portalRequested && parametersSaved)) return false;
  WiFi.setAutoReconnect(true);
  if (portalRequested && parametersSaved) {
    bridgeURL = bridgeParameter.getValue();
    accessToken = tokenParameter.getValue();
    displayInverted = strlen(inversionParameter.getValue()) > 0;
  }
  if (bridgeURL.length() == 0 || accessToken.length() == 0) return false;
  saveBridgeConfig();
  applyPanelInversion();
  fullRenderNeeded = true;
  return true;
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

bool sameUsageWindow(const UsageWindow& left, const UsageWindow& right) {
  return left.available == right.available && left.usedPercent == right.usedPercent && left.resetsAt == right.resetsAt;
}

bool sameProviderCard(const ProviderCard& left, const ProviderCard& right) {
  return strcmp(left.health, right.health) == 0 && strcmp(left.status, right.status) == 0 &&
      strcmp(left.detail, right.detail) == 0 && left.updatedAt == right.updatedAt &&
      sameUsageWindow(left.session, right.session) && sameUsageWindow(left.weekly, right.weekly) &&
      left.resetsAvailable == right.resetsAvailable && left.bankedResets == right.bankedResets;
}

void markBridgeUnavailable(const char* detail) {
  bool changed = bridgeReady || strcmp(bridgeDetail, detail) != 0;
  bridgeReady = false;
  copyText(bridgeDetail, sizeof(bridgeDetail), detail);
  fullRenderNeeded = fullRenderNeeded || changed;
}

bool fetchDashboard() {
  if (WiFi.status() != WL_CONNECTED) {
    serviceWiFiRecovery();
    markBridgeUnavailable("WI-FI OFFLINE");
    return false;
  }
  HTTPClient request;
  if (!request.begin(bridgeURL + "/api/v1/dashboard")) {
    markBridgeUnavailable("BRIDGE URL INVALID");
    return false;
  }
  request.setTimeout(5000);
  request.addHeader("Authorization", "Bearer " + accessToken);
  int status = request.GET();
  if (status != HTTP_CODE_OK) {
    request.end();
    markBridgeUnavailable(status == HTTP_CODE_UNAUTHORIZED || status == HTTP_CODE_FORBIDDEN ? "TOKEN MISMATCH" : "BRIDGE UNREACHABLE");
    return false;
  }
  JsonDocument document;
  DeserializationError error = deserializeJson(document, request.getStream());
  request.end();
  if (error) {
    markBridgeUnavailable("INVALID BRIDGE DATA");
    return false;
  }
  JsonObject providers = document["providers"].as<JsonObject>();
  ProviderCard nextClaude;
  ProviderCard nextCodex;
  parseProvider(providers["claude"].as<JsonObject>(), nextClaude, true);
  parseProvider(providers["codex"].as<JsonObject>(), nextCodex, false);
  bool claudeChanged = !sameProviderCard(claude, nextClaude);
  bool codexChanged = !sameProviderCard(codex, nextCodex);
  bool bridgeChanged = !bridgeReady || strcmp(bridgeDetail, "LIVE SNAPSHOT") != 0;
  claude = nextClaude;
  codex = nextCodex;
  syncedEpoch = document["generated_at"] | static_cast<int64_t>(0);
  timezoneOffsetSeconds = document["timezone_offset_seconds"] | 0;
  lastSyncMillis = millis();
  bridgeReady = true;
  copyText(bridgeDetail, sizeof(bridgeDetail), "LIVE SNAPSHOT");
  claudeCardDirty = claudeCardDirty || claudeChanged;
  codexCardDirty = codexCardDirty || codexChanged;
  if (screen != Screen::Overview && (claudeChanged || codexChanged || bridgeChanged)) fullRenderNeeded = true;
  fullRenderNeeded = fullRenderNeeded || bridgeChanged;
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
  if (now == 0 || updatedAt == 0) return "NO DATA";
  int64_t age = max(static_cast<int64_t>(0), now - updatedAt);
  if (age < 60) return String(age) + "s AGO";
  if (age < 3600) return String(age / 60) + "m AGO";
  return String(age / 3600) + "h AGO";
}

String resetCaption(const UsageWindow& usage) {
  return usage.available ? String("resets ") + countdown(usage.resetsAt) : "no source data";
}

uint16_t providerColor(const ProviderCard& card, uint16_t normal) {
  if (strcmp(card.health, "error") == 0 || strcmp(card.status, "error") == 0) return kCritical;
  if (strcmp(card.health, "stale") == 0 || strcmp(card.status, "limited") == 0 || strcmp(card.status, "attention") == 0) return kWarning;
  if (!card.session.available && !card.weekly.available) return kOffline;
  return normal;
}

const char* activityLabel(const ProviderCard& card) {
  if (strcmp(card.health, "error") == 0) return "OFFLINE";
  if (strcmp(card.health, "stale") == 0) return "STALE";
  if (strcmp(card.health, "unavailable") == 0) return "NO DATA";
  if (strcmp(card.status, "thinking") == 0) return "THINKING";
  if (strcmp(card.status, "working") == 0) return "WORKING";
  if (strcmp(card.status, "attention") == 0) return "NEEDS YOU";
  if (strcmp(card.status, "completed") == 0) return "DONE";
  if (strcmp(card.status, "limited") == 0) return "LIMITED";
  if (strcmp(card.status, "error") == 0) return "ERROR";
  if (strcmp(card.status, "offline") == 0) return "OFFLINE";
  if (strcmp(card.status, "sleep") == 0) return "SLEEPING";
  return "IDLE";
}

uint16_t activityColor(const ProviderCard& card, uint16_t baseColor) {
  if (strcmp(card.health, "error") == 0 || strcmp(card.status, "error") == 0) return kCritical;
  if (strcmp(card.health, "stale") == 0 || strcmp(card.status, "attention") == 0 || strcmp(card.status, "limited") == 0) return kWarning;
  if (strcmp(card.status, "completed") == 0) return kHealthy;
  if (strcmp(card.status, "working") == 0 || strcmp(card.status, "thinking") == 0) return baseColor;
  return kOffline;
}

void drawActivityState(int x, int y, const ProviderCard& card, uint16_t baseColor) {
  uint16_t color = activityColor(card, baseColor);
  tft.fillCircle(x + 13, y + 40, 3, color);
  tft.setTextColor(color, kPanel);
  tft.drawString(activityLabel(card), x + 21, y + 35, 1);
}

void drawUsage(int x, int y, int width, const char* label, const UsageWindow& usage, uint16_t color) {
  tft.setTextColor(kMuted, kPanel);
  tft.drawString(label, x, y, 1);
  tft.setTextColor(kText, kPanel);
  tft.drawRightString(usage.available ? String(usage.usedPercent) + "%" : "--", x + width, y - 4, 2);
  tft.fillRoundRect(x, y + 17, width, 8, 4, kRecessed);
  if (usage.available) {
    int fill = (width * usage.usedPercent) / 100;
    if (fill > 0) tft.fillRoundRect(x, y + 17, max(6, fill), 8, 4, color);
  }
  tft.setTextColor(kMuted, kPanel);
  tft.drawString(resetCaption(usage), x, y + 30, 1);
}

void drawCodexWeekly(int x, int y, int width, const UsageWindow& usage, uint16_t color) {
  tft.setTextColor(kMuted, kPanel);
  tft.drawString("WEEKLY LIMIT", x, y, 1);
  tft.setTextColor(kText, kPanel);
  tft.drawRightString(usage.available ? String(usage.usedPercent) + "%" : "--", x + width, y - 4, 2);
  tft.fillRoundRect(x, y + 34, width, 12, 6, kRecessed);
  if (usage.available) {
    int fill = (width * usage.usedPercent) / 100;
    if (fill > 0) tft.fillRoundRect(x, y + 34, max(8, fill), 12, 6, color);
  }
  tft.setTextColor(kMuted, kPanel);
  tft.drawString(resetCaption(usage), x, y + 51, 1);
}

void drawOverviewCard(int x, const char* name, const ProviderCard& card, uint16_t baseColor, bool isClaude) {
  constexpr int y = 28;
  constexpr int width = 148;
  constexpr int height = 184;
  uint16_t color = providerColor(card, baseColor);
  tft.fillRoundRect(x, y, width, height, 12, kPanel);
  tft.drawRoundRect(x, y, width, height, 12, kBorder);
  tft.setTextColor(color, kPanel);
  tft.drawString(name, x + 10, y + 8, 2);
  dualmeter::marks::drawProviderMark(tft, x + 102, y + 12, baseColor, isClaude);
  drawActivityState(x, y, card, baseColor);
  if (isClaude) {
    drawUsage(x + 10, y + 60, width - 20, "5H WINDOW", card.session, color);
    drawUsage(x + 10, y + 122, width - 20, "7D WINDOW", card.weekly, color);
  } else {
    drawCodexWeekly(x + 10, y + 60, width - 20, card.weekly, color);
    tft.fillRoundRect(x + 10, y + 153, width - 20, 20, 5, kRecessed);
    tft.setTextColor(card.resetsAvailable ? color : kMuted, kRecessed);
    tft.drawCentreString(card.resetsAvailable ? "RESETS  " + String(card.bankedResets) : "RESETS  --", x + width / 2, y + 159, 1);
  }
}

void drawNavigation(Screen active) {
  const char* labels[] = {"OVERVIEW", "ACTIVITY", "SYSTEM"};
  Screen destinations[] = {Screen::Overview, Screen::Activity, Screen::System};
  tft.fillRect(0, kNavigationY, 320, 24, kCanvas);
  for (int index = 0; index < 3; ++index) {
    int x = index * 106 + 2;
    bool selected = active == destinations[index] || (active == Screen::ProviderDetail && index == 0);
    if (selected) tft.fillRoundRect(x, kNavigationY + 2, 102, 19, 5, kPanel);
    tft.setTextColor(selected ? kText : kMuted, selected ? kPanel : kCanvas);
    tft.drawCentreString(labels[index], x + 51, kNavigationY + 7, 1);
  }
}

void renderOverview() {
  tft.fillScreen(kCanvas);
  tft.setTextColor(kText, kCanvas);
  tft.drawString("DUALMETER", 10, 5, 2);
  uint16_t connectionColor = bridgeReady ? kHealthy : kCritical;
  tft.fillCircle(270, 14, 3, connectionColor);
  tft.setTextColor(connectionColor, kCanvas);
  tft.drawRightString(bridgeReady ? "LIVE" : "OFFLINE", 310, 6, 2);
  drawOverviewCard(8, "CLAUDE", claude, kClaude, true);
  drawOverviewCard(164, "CODEX", codex, kCodex, false);
  drawNavigation(Screen::Overview);
  claudeCardDirty = false;
  codexCardDirty = false;
  claudeSessionResetCaption = resetCaption(claude.session);
  claudeWeeklyResetCaption = resetCaption(claude.weekly);
  codexWeeklyResetCaption = resetCaption(codex.weekly);
  lastResetCaptionCheck = millis();
}

void drawActivityTile(int x, const char* name, const ProviderCard& card, uint16_t baseColor, bool isClaude) {
  uint16_t color = providerColor(card, baseColor);
  tft.fillRoundRect(x, 36, 148, 164, 12, kPanel);
  tft.setTextColor(baseColor, kPanel);
  tft.drawString(name, x + 10, 46, 2);
  dualmeter::marks::drawProviderMark(tft, x + 102, 48, baseColor, isClaude);
  tft.setTextColor(activityColor(card, baseColor), kPanel);
  tft.drawString(activityLabel(card), x + 10, 76, 1);
  tft.setTextColor(kMuted, kPanel);
  tft.drawString(card.detail[0] == '\0' ? "no active detail" : upper(card.detail), x + 10, 94, 1);
  tft.drawString("SESSION", x + 10, 122, 1);
  tft.setTextColor(kText, kPanel);
  tft.drawString(card.session.available ? String(card.session.usedPercent) + "%" : "--", x + 10, 138, 2);
  tft.setTextColor(kMuted, kPanel);
  tft.drawString(ageLabel(card.updatedAt), x + 10, 168, 1);
  tft.drawString("TAP FOR DETAIL", x + 10, 184, 1);
}

void renderActivity() {
  tft.fillScreen(kCanvas);
  tft.setTextColor(kText, kCanvas);
  tft.drawString("ACTIVITY", 10, 7, 2);
  drawActivityTile(8, "CLAUDE", claude, kClaude, true);
  drawActivityTile(164, "CODEX", codex, kCodex, false);
  drawNavigation(Screen::Activity);
}

void renderProviderDetail() {
  const ProviderCard& card = selectedClaude ? claude : codex;
  const char* name = selectedClaude ? "CLAUDE" : "CODEX";
  uint16_t baseColor = selectedClaude ? kClaude : kCodex;
  uint16_t color = providerColor(card, baseColor);
  tft.fillScreen(kCanvas);
  tft.fillRoundRect(8, 5, 52, 18, 5, kPanel);
  tft.setTextColor(kMuted, kPanel);
  tft.drawCentreString("BACK", 34, 10, 1);
  tft.setTextColor(baseColor, kCanvas);
  tft.drawString(name, 76, 7, 2);
  tft.fillRoundRect(8, 34, 304, 166, 12, kPanel);
  dualmeter::marks::drawProviderMark(tft, 264, 46, baseColor, selectedClaude);
  tft.setTextColor(activityColor(card, baseColor), kPanel);
  tft.drawString(activityLabel(card), 22, 50, 2);
  tft.setTextColor(kMuted, kPanel);
  tft.drawString(card.detail[0] == '\0' ? "no active detail" : upper(card.detail), 22, 76, 1);
  tft.drawString("SOURCE " + ageLabel(card.updatedAt), 22, 92, 1);
  drawUsage(22, 112, 270, "SESSION", card.session, color);
  drawUsage(22, 158, 270, "WEEKLY", card.weekly, color);
  if (!selectedClaude) {
    tft.setTextColor(card.resetsAvailable ? color : kMuted, kPanel);
    tft.drawString(card.resetsAvailable ? "BANKED RESETS  " + String(card.bankedResets) : "BANKED RESETS  --", 22, 188, 1);
  }
  drawNavigation(Screen::ProviderDetail);
}

void drawButton(int x, int y, int width, const char* label, bool selected = false) {
  tft.fillRoundRect(x, y, width, 18, 5, selected ? kRecessed : kPanel);
  tft.drawRoundRect(x, y, width, 18, 5, selected ? kText : kBorder);
  tft.setTextColor(selected ? kText : kMuted, selected ? kRecessed : kPanel);
  tft.drawCentreString(label, x + width / 2, y + 5, 1);
}

String syncLabel() {
  return lastSyncMillis == 0 ? "NEVER" : String((millis() - lastSyncMillis) / 1000) + "s AGO";
}

void renderSystem() {
  tft.fillScreen(kCanvas);
  tft.setTextColor(kText, kCanvas);
  tft.drawString("SYSTEM", 10, 7, 2);
  tft.fillRoundRect(8, 34, 304, 52, 10, kPanel);
  tft.setTextColor(bridgeReady ? kHealthy : kCritical, kPanel);
  tft.drawString(bridgeReady ? "BRIDGE LIVE" : "BRIDGE OFFLINE", 20, 44, 1);
  tft.setTextColor(kMuted, kPanel);
  tft.drawString(WiFi.status() == WL_CONNECTED ? String("WI-FI ") + WiFi.RSSI() + " dBm" : "WI-FI OFFLINE", 20, 58, 1);
  tft.drawString("LAST SYNC " + syncLabel(), 20, 72, 1);

  tft.fillRoundRect(8, 96, 304, 38, 10, kPanel);
  tft.setTextColor(kText, kPanel);
  tft.drawString("BRIGHTNESS", 20, 105, 1);
  tft.setTextColor(kHealthy, kPanel);
  tft.drawString(String(map(brightness, kMinimumBrightness, 255, 0, 100)) + "%", 112, 105, 1);
  drawButton(190, 104, 42, "-");
  drawButton(258, 104, 42, "+");

  tft.fillRoundRect(8, 142, 304, 66, 10, kPanel);
  tft.setTextColor(kText, kPanel);
  tft.drawString("QUIET HOURS", 20, 150, 1);
  drawButton(240, 146, 60, quietHoursEnabled() ? "ON" : "OFF", quietHoursEnabled());
  tft.setTextColor(kMuted, kPanel);
  tft.drawString("START " + (quietHoursEnabled() ? hourLabel(quietStartHour) : "--:--"), 20, 170, 1);
  drawButton(190, 164, 42, "-");
  drawButton(258, 164, 42, "+");
  tft.drawString("END   " + (quietHoursEnabled() ? hourLabel(quietEndHour) : "--:--"), 20, 190, 1);
  drawButton(190, 184, 42, "-");
  drawButton(258, 184, 42, "+");
  drawNavigation(Screen::System);
}

bool touchCalibrationActive() {
  return touchCalibrationState != TouchCalibrationState::Inactive;
}

void drawCalibrationTarget(int x, int y, uint16_t color) {
  tft.drawCircle(x, y, 13, color);
  tft.drawCircle(x, y, 7, color);
  tft.drawFastHLine(x - 17, y, 34, color);
  tft.drawFastVLine(x, y - 17, 34, color);
}

void renderTouchCalibration() {
  static const char* labels[] = {"TOP LEFT", "TOP RIGHT", "BOTTOM RIGHT", "BOTTOM LEFT"};
  tft.fillScreen(kCanvas);
  tft.fillRect(0, 0, 320, 3, kWarning);
  tft.setTextColor(kText, kCanvas);
  tft.drawString("TOUCH CALIBRATION", 10, 6, 2);
  tft.setTextColor(kMuted, kCanvas);
  tft.drawRightString("BOOT 2s: CANCEL", 310, 10, 1);

  for (uint8_t index = 0; index < 4; ++index) {
    uint16_t color = index < calibrationPointIndex ? kHealthy : kBorder;
    if (index == calibrationPointIndex && touchCalibrationState != TouchCalibrationState::Saved) color = kWarning;
    drawCalibrationTarget(kCalibrationTargetX[index], kCalibrationTargetY[index], color);
  }

  if (touchCalibrationState == TouchCalibrationState::Saved) {
    tft.setTextColor(kHealthy, kCanvas);
    tft.drawCentreString("CALIBRATION SAVED", 160, 92, 2);
    tft.setTextColor(kMuted, kCanvas);
    tft.drawCentreString("RETURNING TO DASHBOARD", 160, 122, 1);
    return;
  }

  if (touchCalibrationState == TouchCalibrationState::Retry) {
    tft.setTextColor(kCritical, kCanvas);
    tft.drawCentreString("CALIBRATION REJECTED", 160, 82, 2);
    tft.setTextColor(kMuted, kCanvas);
    tft.drawCentreString("TAP EACH TARGET AGAIN", 160, 112, 1);
    tft.drawCentreString("AND HOLD BRIEFLY", 160, 128, 1);
    return;
  }

  tft.setTextColor(kText, kCanvas);
  tft.drawCentreString(String("TARGET ") + String(calibrationPointIndex + 1) + "/4", 160, 76, 2);
  tft.setTextColor(kWarning, kCanvas);
  tft.drawCentreString(labels[calibrationPointIndex], 160, 106, 2);
  tft.setTextColor(kMuted, kCanvas);
  tft.drawCentreString(touchCalibrationState == TouchCalibrationState::Sampling ? "HOLD UNTIL YOU RELEASE" : "TAP AND HOLD THE HIGHLIGHTED TARGET", 160, 136, 1);
  tft.drawCentreString("SAFE DEFAULTS STAY ACTIVE UNTIL SAVED", 160, 154, 1);
}

void beginTouchCalibration() {
  calibrationPointIndex = 0;
  calibrationContactActive = false;
  calibrationSampleCount = 0;
  calibrationSampleXTotal = 0;
  calibrationSampleYTotal = 0;
  touchPressed = false;
  touchCalibrationState = TouchCalibrationState::Prompt;
  fullRenderNeeded = true;
}

void cancelTouchCalibration() {
  touchCalibrationState = TouchCalibrationState::Inactive;
  calibrationContactActive = false;
  touchPressed = false;
  fullRenderNeeded = true;
}

void render() {
  if (touchCalibrationActive()) {
    renderTouchCalibration();
    fullRenderNeeded = false;
    return;
  }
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
  if (configButtonCalibrationHintShown) renderCalibrationHoldHint();
  else if (configButtonHintShown) renderSetupHoldHint();
  fullRenderNeeded = false;
}

void renderDirtyCards() {
  if (touchCalibrationActive()) return;
  if (screen != Screen::Overview) return;
  bool painted = false;
  if (claudeCardDirty) {
    drawOverviewCard(8, "CLAUDE", claude, kClaude, true);
    claudeSessionResetCaption = resetCaption(claude.session);
    claudeWeeklyResetCaption = resetCaption(claude.weekly);
    claudeCardDirty = false;
    painted = true;
  }
  if (codexCardDirty) {
    drawOverviewCard(164, "CODEX", codex, kCodex, false);
    codexWeeklyResetCaption = resetCaption(codex.weekly);
    codexCardDirty = false;
    painted = true;
  }
  if (painted) lastResetCaptionCheck = millis();
}

void refreshResetCaption(int x, int textY, int width, const UsageWindow& usage, String& cachedCaption) {
  String caption = resetCaption(usage);
  if (caption == cachedCaption) return;
  cachedCaption = caption;
  tft.fillRect(x, textY, width, 8, kPanel);
  tft.setTextColor(kMuted, kPanel);
  tft.drawString(caption, x, textY, 1);
}

void renderResetCaptionChanges() {
  if (touchCalibrationActive()) return;
  if (screen != Screen::Overview || !bridgeReady || millis() - lastResetCaptionCheck < 1000) return;
  lastResetCaptionCheck = millis();
  refreshResetCaption(18, 118, 128, claude.session, claudeSessionResetCaption);
  refreshResetCaption(18, 180, 128, claude.weekly, claudeWeeklyResetCaption);
  refreshResetCaption(174, 139, 128, codex.weekly, codexWeeklyResetCaption);
}

void adjustHour(int& value, int direction) {
  value = (value + direction + 24) % 24;
}

bool navigateFromFooter(uint16_t x, uint16_t y) {
  if (y < kNavigationY) return false;
  if (x < 106) screen = Screen::Overview;
  else if (x < 212) screen = Screen::Activity;
  else screen = Screen::System;
  return true;
}

bool handleSystemTouch(uint16_t x, uint16_t y) {
  if (y >= 96 && y < 134 && (x >= 180 && x <= 310)) {
    brightness = constrain(static_cast<int>(brightness) + (x < 245 ? -25 : 25), kMinimumBrightness, 255);
    saveDisplaySettings();
    applyBrightness();
    return true;
  }
  if (y >= 142 && y < 164 && x >= 230) {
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
  if (y >= 164 && y < 184 && quietHoursEnabled() && x >= 180) {
    adjustHour(quietStartHour, x < 245 ? -1 : 1);
    saveDisplaySettings();
    applyBrightness();
    return true;
  }
  if (y >= 184 && y < 208 && quietHoursEnabled() && x >= 180) {
    adjustHour(quietEndHour, x < 245 ? -1 : 1);
    saveDisplaySettings();
    applyBrightness();
    return true;
  }
  return false;
}

bool routeTouch(uint16_t x, uint16_t y) {
  if (navigateFromFooter(x, y)) return true;
  switch (screen) {
    case Screen::Overview:
      if (y >= 28 && y < 212) {
        selectedClaude = x < 160;
        screen = Screen::ProviderDetail;
        return true;
      }
      return false;
    case Screen::Activity:
      if (y >= 36 && y < 200) {
        selectedClaude = x < 160;
        screen = Screen::ProviderDetail;
        return true;
      }
      return false;
    case Screen::ProviderDetail:
      if (y < 28 && x < 70) {
        screen = Screen::Overview;
        return true;
      }
      return false;
    case Screen::System:
      return handleSystemTouch(x, y);
  }
  return false;
}

uint16_t mapTouchX(int rawPortraitY) {
  // The known-good CYD reference uses XPT2046 rotation 0 in portrait. Our UI
  // is TFT rotation 1 (landscape), so portrait Y becomes landscape X.
  return constrain(map(rawPortraitY, touchCalibration.screenXAtLeft, touchCalibration.screenXAtRight, 0, 319), 0, 319);
}

uint16_t mapTouchY(int rawPortraitX) {
  // Portrait X becomes landscape Y, with the rotation-1 axis reversed.
  return constrain(map(rawPortraitX, touchCalibration.screenYAtTop, touchCalibration.screenYAtBottom, 0, 239), 0, 239);
}

void finishTouchCalibrationPoint() {
  if (calibrationSampleCount < 3) {
    touchCalibrationState = TouchCalibrationState::Prompt;
    fullRenderNeeded = true;
    return;
  }

  calibrationPoints[calibrationPointIndex].x = calibrationSampleXTotal / calibrationSampleCount;
  calibrationPoints[calibrationPointIndex].y = calibrationSampleYTotal / calibrationSampleCount;
  ++calibrationPointIndex;
  calibrationSampleCount = 0;
  calibrationSampleXTotal = 0;
  calibrationSampleYTotal = 0;

  if (calibrationPointIndex < 4) {
    touchCalibrationState = TouchCalibrationState::Prompt;
    fullRenderNeeded = true;
    return;
  }

  int rawAtLeft = (calibrationPoints[0].y + calibrationPoints[3].y) / 2;
  int rawAtRight = (calibrationPoints[1].y + calibrationPoints[2].y) / 2;
  int rawAtTop = (calibrationPoints[0].x + calibrationPoints[1].x) / 2;
  int rawAtBottom = (calibrationPoints[2].x + calibrationPoints[3].x) / 2;
  TouchCalibration candidate;
  candidate.screenXAtLeft = rawAtScreenEdge(rawAtLeft, rawAtRight, kCalibrationTargetX[0], kCalibrationTargetX[1], 0);
  candidate.screenXAtRight = rawAtScreenEdge(rawAtLeft, rawAtRight, kCalibrationTargetX[0], kCalibrationTargetX[1], 319);
  candidate.screenYAtTop = rawAtScreenEdge(rawAtTop, rawAtBottom, kCalibrationTargetY[0], kCalibrationTargetY[2], 0);
  candidate.screenYAtBottom = rawAtScreenEdge(rawAtTop, rawAtBottom, kCalibrationTargetY[0], kCalibrationTargetY[2], 239);

  if (!touchCalibrationIsValid(candidate)) {
    calibrationPointIndex = 0;
    touchCalibrationState = TouchCalibrationState::Retry;
    fullRenderNeeded = true;
    return;
  }

  touchCalibration = candidate;
  saveTouchCalibration();
  calibrationSavedAt = millis();
  touchCalibrationState = TouchCalibrationState::Saved;
  fullRenderNeeded = true;
}

void serviceTouchCalibration() {
  if (touchCalibrationState == TouchCalibrationState::Saved) {
    if (millis() - calibrationSavedAt >= kCalibrationSavedNoticeMs) cancelTouchCalibration();
    return;
  }

  bool pressed = touch.touched();
  if (!pressed) {
    if (calibrationContactActive) {
      calibrationContactActive = false;
      finishTouchCalibrationPoint();
    }
    return;
  }

  if (!calibrationContactActive) {
    if (touchCalibrationState == TouchCalibrationState::Retry) {
      calibrationPointIndex = 0;
      touchCalibrationState = TouchCalibrationState::Prompt;
    }
    calibrationContactActive = true;
    calibrationSampleCount = 0;
    calibrationSampleXTotal = 0;
    calibrationSampleYTotal = 0;
    touchCalibrationState = TouchCalibrationState::Sampling;
    fullRenderNeeded = true;
  }

  if (calibrationSampleCount >= 16) return;
  TS_Point point = touch.getPoint();
  calibrationSampleXTotal += point.x;
  calibrationSampleYTotal += point.y;
  ++calibrationSampleCount;
}

void serviceTouch() {
  if (touchCalibrationActive()) {
    serviceTouchCalibration();
    return;
  }
  if (!touch.touched()) {
    touchPressed = false;
    return;
  }
  if (touchPressed || millis() - lastTouchAt < kTouchDebounceMs) return;
  TS_Point point = touch.getPoint();
  uint16_t x = mapTouchX(point.y);
  uint16_t y = mapTouchY(point.x);
  touchPressed = true;
  lastTouchAt = millis();
  if (routeTouch(x, y)) fullRenderNeeded = true;
}

void serviceConfigButton() {
  bool pressed = digitalRead(kConfigButtonPin) == LOW;
  if (touchCalibrationActive()) {
    if (!pressed) {
      configButtonPressedAt = 0;
      configButtonHandled = false;
      return;
    }
    if (configButtonPressedAt == 0) {
      configButtonPressedAt = millis();
      configButtonHandled = false;
      return;
    }
    if (!configButtonHandled && millis() - configButtonPressedAt >= kConfigButtonHoldMs) {
      configButtonHandled = true;
      cancelTouchCalibration();
    }
    return;
  }

  if (!pressed) {
    if (configButtonPressedAt != 0 && !configButtonHandled) {
      uint32_t heldFor = millis() - configButtonPressedAt;
      configButtonHandled = true;
      if (heldFor >= kCalibrationButtonHoldMs) {
        beginTouchCalibration();
      } else if (heldFor >= kConfigButtonHoldMs) {
        bool configured = configureBridge(true);
        applyPanelInversion();
        bridgeReady = false;
        fullRenderNeeded = true;
        if (configured) fetchDashboard();
      }
    }
    if (configButtonHintShown || configButtonCalibrationHintShown) fullRenderNeeded = true;
    configButtonPressedAt = 0;
    configButtonHandled = false;
    configButtonHintShown = false;
    configButtonCalibrationHintShown = false;
    return;
  }
  if (configButtonPressedAt == 0) {
    configButtonPressedAt = millis();
    return;
  }
  if (configButtonHandled) return;
  uint32_t heldFor = millis() - configButtonPressedAt;
  if (heldFor >= kCalibrationButtonHoldMs && !configButtonCalibrationHintShown) {
    configButtonCalibrationHintShown = true;
    renderCalibrationHoldHint();
  } else if (heldFor >= kConfigButtonHoldMs && !configButtonHintShown) {
    configButtonHintShown = true;
    renderSetupHoldHint();
  }
}

}  // namespace

void setup() {
  Serial.begin(115200);
  loadBridgeConfig();
  tft.init();
  applyPanelInversion();
  tft.setRotation(1);
  ledcSetup(kBacklightChannel, 5000, 8);
  ledcAttachPin(TFT_BL, kBacklightChannel);
  applyBrightness();
  pinMode(kConfigButtonPin, INPUT_PULLUP);
  touchSPI.begin(kTouchClockPin, kTouchMisoPin, kTouchMosiPin, kTouchChipSelectPin);
  touch.begin(touchSPI);
  touch.setRotation(0);
  if (!configureBridge()) bridgeReady = false;
  WiFi.setAutoReconnect(true);
  fetchDashboard();
  render();
}

void loop() {
  serviceConfigButton();
  serviceTouch();
  serviceWiFiRecovery();
  if (millis() - lastRefresh >= kRefreshMs) {
    lastRefresh = millis();
    fetchDashboard();
  }
  if (millis() - lastBrightnessCheck >= kBrightnessCheckMs) {
    lastBrightnessCheck = millis();
    applyBrightness();
  }
  if (fullRenderNeeded) render();
  else renderDirtyCards();
  renderResetCaptionChanges();
  delay(20);
}
