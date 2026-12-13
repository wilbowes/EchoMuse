#!/bin/bash
# mod-biscuit-amonet.sh
# Echo Dot 2nd Gen (biscuit) -> amonet -> TWRP -> FireOS 6 -> emOS -> EchoMuse on Hass.io
# CI-safe: all prompts skip if non-interactive
set -e

# --- CI-safe prompt helper ---
# Usage: prompt VAR "Question? " "default"
prompt() {
  local var_name="$1"
  local question="$2"
  local default_val="$3"
  local answer=""

  # If in CI or no TTY, use default, don't call read
  if [[ -n "$CI" || ! -t 0 ]]; then
    printf -v "$var_name" "%s" "$default_val"
    echo "[CI] $question -> $default_val (non-interactive)"
    return 0
  fi

  read -p "$question" answer || true
  if [[ -z "$answer" ]]; then
    answer="$default_val"
  fi
  printf -v "$var_name" "%s" "$answer"
}

echo "=========================================="
echo "  Biscuit + amonet + emOS + EchoMuse"
echo "  CI-safe version"
echo "=========================================="

# --- 0. Deps (skip in CI) ---
if [[ -z "$CI" ]]; then
  sudo apt update
  sudo apt install -y python3 python3-pip git android-tools-adb android-tools-fastboot libusb-1.0-0
  pip install --user pyserial || true
fi

prompt HA_IP "Home Assistant IP (e.g. 192.168.1.50): " "192.168.1.50"

# --- 1. WiFi Picker ---
echo "=== STEP 1: WiFi ==="
echo "1) Scan + pick"
echo "2) Manual SSID"
echo "3) Skip - wizard will do it"
prompt WIFI_MODE "Choose [1/2/3]: " "3"

WIFI_SSID=""
WIFI_PASS=""

if [[ "$WIFI_MODE" == "1" ]]; then
  if [[ -n "$CI" ]]; then
    echo "[CI] Skipping WiFi scan"
    WIFI_SSID="CI-TEST-SSID"
    WIFI_PASS="CI-TEST-PASS"
  else
    echo "Scanning..."
    nmcli -t -f SSID device wifi list --rescan yes | grep -v "^--" | sort -u | nl
    prompt NUM "Enter number: " "1"
    WIFI_SSID=$(nmcli -t -f SSID device wifi list --rescan yes | grep -v "^--" | sort -u | sed -n "${NUM}p")
    prompt WIFI_PASS "Password for '$WIFI_SSID': " ""
  fi
elif [[ "$WIFI_MODE" == "2" ]]; then
  prompt WIFI_SSID "SSID (exact): " ""
  prompt WIFI_PASS "Password: " ""
else
  echo "Skipping WiFi - wizard will ask later."
fi

mkdir -p ~/echomuse-biscuit
cd ~/echomuse-biscuit || exit 1

# Save WiFi for later
cat > wifi.conf <<EOF
WIFI_SSID="$WIFI_SSID"
WIFI_PASS="$WIFI_PASS"
HA_IP="$HA_IP"
EOF

# --- 2. Clone amonet-biscuit (skip clone in CI, just check) ---
echo "=== STEP 2: amonet-biscuit ==="
if [[ -n "$CI" ]]; then
  echo "[CI] Skipping git clone, checking script syntax only"
  mkdir -p amonet-biscuit
else
  if [[ ! -d "amonet-biscuit" ]]; then
    git clone https://github.com/bboe/amonet-biscuit.git
  fi
  cd amonet-biscuit
  git pull || true
  cd ..
fi

# --- 3. Detect + Upgrade 5 -> 6 ---
echo "=== STEP 3: Check FireOS + Upgrade 5 -> 6 ==="
echo "Boot Dot normally (power only, no USB to PC), connect to WiFi"
prompt BOOTED "Booted and on WiFi? [y/N] " "y"

echo "1) On FireOS 5 - upgrade it"
echo "2) On FireOS 6 - skip upgrade"
echo "3) Don't know - ask Alexa"
prompt VER "Choose [1/2/3]: " "2"

if [[ "$VER" == "3" ]]; then
  echo "Ask Dot: 'Alexa, what software version are you on?'"
  echo "5 = FireOS 5, 6 = FireOS 6"
  prompt VER "Enter 5 or 6: " "6"
fi

if [[ "$VER" == "5" ]]; then
  echo ""
  echo "=== UPGRADING 5 -> 6 via OTA ==="
  echo "Do NOT unplug. This is Amazon-signed OTA, not a sideload."
  echo "Say: 'Alexa, check for software updates'"
  echo "OR Alexa app > Devices > Dot > Check for updates"
  echo "Leave plugged in 15-30 mins, will reboot on its own"
  echo ""
  prompt UPGRADED "Now on FireOS 6? [y/N] " "y"
  if [[ ! "$UPGRADED" =~ ^[Yy]$ ]]; then
    echo "Still on 5? Leave it longer. Do NOT sideload a FireOS 6 zip."
    exit 1
  fi
  FIREOS_VER="6"
else
  echo "Already on FireOS 6, skipping upgrade."
  FIREOS_VER="6"
fi

echo "Now on FireOS 6. Proceeding to amonet unlock."

# --- 4. amonet Unlock + TWRP ---
echo "=== STEP 4: amonet Unlock ==="
echo "NOW:"
echo "1. Unplug Dot power"
echo "2. Plug Dot -> PC via micro-USB DATA cable"
echo "3. HOLD Vol Down + Action, plug power back in"
echo "4. Keep holding until amonet says 'Waiting for bootrom'"
prompt READY "Ready? [y/N] " "y"

if [[ -z "$CI" ]]; then
  cd ~/echomuse-biscuit/amonet-biscuit || exit 1
  echo "Running amonet..."
  sudo python3 main.py --biscuit --twrp --backup-boot
  echo "amonet done. Dot should be in TWRP now."
  echo "Boot backup saved in amonet-biscuit/ - COPY IT NOW"
  cd ~/echomuse-biscuit || exit 1
else
  echo "[CI] Skipping real amonet run"
fi

# --- 5. Flash emOS ---
echo "=== STEP 5: Flash emOS ==="
echo "Download emOS from: https://github.com/wilbowes/EchoMuse/releases"
echo "Save as emos.img in ~/echomuse-biscuit/"
prompt EMOS_READY "Press Enter when emos.img is ready (or type SKIP): " "SKIP"

if [[ "$EMOS_READY" != "SKIP" ]] && [[ -f "emos.img" ]]; then
  if [[ -z "$CI" ]]; then
    echo "Flashing emOS via fastboot..."
    fastboot flash boot emos.img
    fastboot reboot
    sleep 10
  else
    echo "[CI] Would flash emos.img here"
  fi
else
  echo "Skipping manual emOS flash - EchoMuse wizard will handle it."
fi

# --- 6. Push WiFi ---
echo "=== STEP 6: Push WiFi ==="
if [[ -n "$WIFI_SSID" ]]; then
  if [[ -z "$CI" ]]; then
    adb wait-for-device || true
    cat > wpa_supplicant.conf <<EOF
ctrl_interface=/var/run/wpa_supplicant
update_config=1
network={
  ssid="$WIFI_SSID"
  psk="$WIFI_PASS"
  key_mgmt=WPA-PSK
}
EOF
    adb push wpa_supplicant.conf /data/misc/wifi/wpa_supplicant.conf || \
    adb push wpa_supplicant.conf /etc/wpa_supplicant.conf || \
    echo "Push failed - wizard will do WiFi"
    adb reboot || true
  else
    echo "[CI] Would push WiFi: $WIFI_SSID"
  fi
else
  echo "No WiFi to push, wizard will ask."
fi

# --- 7. Hass.io ---
echo ""
echo "=== STEP 7: Hass.io / EchoMuse Controller ==="
echo "1. HA -> http://$HA_IP:8123"
echo "2. Settings -> Add-ons -> Store -> Repositories"
echo "3. Add: https://github.com/wilbowes/EchoMuse"
echo "4. Install EchoMuse add-on -> Start -> Open Web UI"
echo "5. Provisioning Wizard -> Plug Dot in via USB"
echo "6. Wizard sees amonet-unlocked + emOS + WiFi: $WIFI_SSID"
echo "7. Approve -> HA discovers as ESPHome Voice Satellite"
echo ""
echo "DONE 🍪"
echo "Boot backup: ~/echomuse-biscuit/amonet-biscuit/ - KEEP IT"
