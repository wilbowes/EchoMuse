#!/bin/bash
# mod-biscuit-amonet.sh
# Echo Dot 2nd Gen (biscuit) -> amonet -> TWRP -> FireOS 6 -> emOS -> EchoMuse on Hass.io
set -e

echo "=========================================="
echo "  Biscuit + amonet + emOS + EchoMuse"
echo "=========================================="

# --- 0. Deps ---
sudo apt update
sudo apt install -y python3 python3-pip git android-tools-adb android-tools-fastboot libusb-1.0-0
pip install --user pyserial

read -p "Home Assistant IP: " HA_IP

# --- 1. WiFi Picker ---
echo "=== WiFi ==="
echo "1) Scan + pick"
echo "2) Manual SSID"
echo "3) Skip"
read -p "Choose [1/2/3]: " WIFI_MODE

if [ "$WIFI_MODE" == "1" ]; then
  nmcli -t -f SSID device wifi list --rescan yes | grep -v "^--" | sort -u | nl
  read -p "Number: " NUM
  WIFI_SSID=$(nmcli -t -f SSID device wifi list --rescan yes | grep -v "^--" | sort -u | sed -n "${NUM}p")
  read -s -p "Password for '$WIFI_SSID': " WIFI_PASS; echo ""
elif [ "$WIFI_MODE" == "2" ]; then
  read -p "SSID: " WIFI_SSID
  read -s -p "Password: " WIFI_PASS; echo ""
else
  WIFI_SSID=""; WIFI_PASS=""
fi

mkdir -p ~/echomuse-biscuit && cd ~/echomuse-biscuit

# --- 2. Clone amonet-biscuit ---
echo "=== Cloning amonet-biscuit ==="
if [ ! -d "amonet-biscuit" ]; then
  git clone https://github.com/bboe/amonet-biscuit.git
fi
cd amonet-biscuit
git pull
cd ..

# --- 3. Check version + Upgrade 5 -> 6 if needed ---
echo "=== Check FireOS Version ==="
echo "Boot Dot normally (power only, no USB to PC), connect to WiFi"
read -p "Booted? [y/N] " BOOTED

echo "1) It's on FireOS 5 - upgrade it"
echo "2) It's on FireOS 6 - skip upgrade"
echo "3) Don't know - ask Alexa"
read -p "Choose: " VER

if [ "$VER" == "3" ]; then
  echo "Ask: 'Alexa, what software version are you on?'"
  read -p "5 or 6? " VER
fi

if [ "$VER" == "5" ]; then
  echo "=== UPGRADING 5 -> 6 via OTA (amonet can't do this, Amazon OTA does) ==="
  echo "Say: 'Alexa, check for software updates'"
  echo "OR Alexa app > Devices > Dot > Check for updates"
  echo "Leave plugged in 15-30 mins, will reboot on its own"
  read -p "Now on FireOS 6? [y/N] " UPGRADED
  [[ "$UPGRADED" =~ ^[Yy]$ ]] || { echo "Wait longer, don't sideload a zip"; exit 1; }
fi

echo "Now on FireOS 6. Proceeding to amonet unlock."

# --- 4. amonet Unlock + TWRP ---
echo "=== amonet Unlock ==="
echo "NOW:"
echo "1. Unplug Dot power"
echo "2. Plug Dot -> PC via micro-USB DATA cable"
echo "3. HOLD Vol Down + Action, plug power back in"
echo "4. Keep holding until amonet says 'Waiting for bootrom'"
read -p "Ready? [y/N] " READY
[[ "$READY" =~ ^[Yy]$ ]] || exit 1

cd ~/echomuse-biscuit/amonet-biscuit
echo "Running amonet..."
# This is the core amonet command for biscuit
# --biscuit = Dot 2nd Gen, --twrp = flash TWRP, --boot = backup boot
sudo python3 main.py --biscuit --twrp --backup-boot

echo "amonet done. Dot should be in TWRP now."
echo "Boot backup saved in amonet-biscuit/ - COPY IT NOW"

# --- 5. Flash emOS ---
echo "=== Flash emOS ==="
cd ~/echomuse-biscuit
echo "Download emOS from: https://github.com/wilbowes/EchoMuse/releases"
echo "Save as emos.img in ~/echomuse-biscuit/"
read -p "Press Enter when emos.img is ready (or type SKIP): " EMOS_READY

if [ "$EMOS_READY" != "SKIP" ] && [ -f "emos.img" ]; then
  echo "Flashing emOS via fastboot..."
  fastboot flash boot emos.img
  fastboot reboot
  sleep 10
else
  echo "Skipping - EchoMuse wizard will flash emOS"
fi

# --- 6. Push WiFi ---
echo "=== Push WiFi ==="
if [ -n "$WIFI_SSID" ]; then
  adb wait-for-device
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
fi

# --- 7. Hass.io ---
echo ""
echo "=== Hass.io ==="
echo "1. HA -> http://$HA_IP:8123"
echo "2. Settings -> Add-ons -> Store -> Repositories"
echo "3. Add: https://github.com/wilbowes/EchoMuse"
echo "4. Install EchoMuse add-on -> Start -> Open Web UI"
echo "5. Provisioning Wizard -> Plug Dot in via USB"
echo "6. Wizard sees amonet-unlocked + emOS + WiFi: $WIFI_SSID"
echo "7. Approve -> HA discovers as ESPHome Voice Satellite"
echo ""
echo "DONE 🍪"
