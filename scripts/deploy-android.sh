#!/usr/bin/env bash
set -euo pipefail

# One-command Android deployment for KiteEdge via ADB (no root, no Termux required).
# Mirrors EdgeDeck's proven Android daemon conventions:
#   - Static Go ARM64 binary (CGO_ENABLED=0) with embedded React PWA
#   - Official zerodha/kite-cli aarch64-unknown-linux-musl binary (SHA-256 verified)
#   - Persistent /data/local/tmp/kite-edge/data/ (never overwritten on redeploy)
#   - Lightweight restart watchdog script + log rotation
#   - Android keep-alive rules (disable Doze, disable Phantom Process Killer, Wi-Fi never sleep)
#   - Embedded Tailscale (tsnet) HTTPS + local LAN HTTP fallback

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
export PATH="${HOME}/.local/bin:/usr/local/go/bin:${HOME}/Android/Sdk/platform-tools:${PATH}"

DEVICE_DIR="/data/local/tmp/kite-edge"
PORT="${KITEEDGE_PORT:-8080}"
MODE="local"
ACTION="start"
HOSTNAME_VAL="${KITEEDGE_HOSTNAME:-kite-edge}"
TS_KEY="${TS_AUTHKEY:-}"
PIN_ARG=""
SERIAL="${ANDROID_SERIAL:-}"
KEEP_ALIVE=1

usage() {
  cat <<'EOF'
Usage: ./scripts/deploy-android.sh [options]

Modes:
  --local                Local LAN + USB ADB forward mode (default, http://127.0.0.1:<port>)
  --tailscale            Private Tailnet HTTPS (tsnet) + local LAN fallback
  --public, --funnel     Public HTTPS (Tailscale Funnel) + local LAN fallback
  --stop                 Stop KiteEdge daemon & watchdog on the connected Android phone

Options:
  --ts-authkey <key>     Tailscale Auth Key for unattended login (or set TS_AUTHKEY env var)
  --hostname <name>      Tailscale device hostname (default: kite-edge)
  --pin <pin>            Custom dashboard Access PIN (minimum 4 characters)
  --port <port>          HTTP port for local/LAN fallback (default: 8080)
  --serial <adb-serial>  Target a specific ADB device serial
  --no-keep-alive        Skip disabling Doze / Phantom Process Killer / Wi-Fi sleep
  -h, --help             Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --local) MODE="local"; shift ;;
    --tailscale) MODE="tailscale"; shift ;;
    --public|--funnel) MODE="funnel"; shift ;;
    --stop) ACTION="stop"; shift ;;
    --ts-authkey)
      TS_KEY="${2:?missing ts-authkey}"
      if [[ "${MODE}" == "local" ]]; then MODE="tailscale"; fi
      shift 2
      ;;
    --hostname) HOSTNAME_VAL="${2:?missing hostname}"; shift 2 ;;
    --pin) PIN_ARG="${2:?missing pin}"; shift 2 ;;
    --port) PORT="${2:?missing port}"; shift 2 ;;
    --serial) SERIAL="${2:?missing serial}"; shift 2 ;;
    --no-keep-alive) KEEP_ALIVE=0; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; usage; exit 1 ;;
  esac
done

if [[ -n "${SERIAL}" ]]; then
  export ANDROID_SERIAL="${SERIAL}"
fi

if ! command -v adb >/dev/null 2>&1; then
  echo "Error: 'adb' not found in PATH. Install android-tools-adb / platform-tools." >&2
  exit 1
fi

adb start-server >/dev/null 2>&1 || true
DEVICE_COUNT="$(adb devices | awk 'NR>1 && $2=="device" {count++} END {print count+0}')"
if [[ "${DEVICE_COUNT}" -eq 0 ]]; then
  echo "Error: No authorized ADB device found. Plug in USB, enable USB Debugging, accept the popup, and check 'adb devices'." >&2
  exit 1
fi
if [[ "${DEVICE_COUNT}" -gt 1 && -z "${ANDROID_SERIAL:-}" ]]; then
  echo "Error: Multiple ADB devices connected. Re-run with --serial <device-id>." >&2
  adb devices -l
  exit 1
fi
adb wait-for-device

stop_device_daemon() {
  adb shell -n "
    touch '${DEVICE_DIR}/.stop_watchdog'
    if [ -f '${DEVICE_DIR}/watchdog.pid' ]; then
      wpid=\$(cat '${DEVICE_DIR}/watchdog.pid' 2>/dev/null || true)
      if [ -n \"\$wpid\" ]; then kill -TERM \"\$wpid\" 2>/dev/null || true; fi
      rm -f '${DEVICE_DIR}/watchdog.pid'
    fi
    pkill -x kite-edge 2>/dev/null || pkill -f '[/]data/local/tmp/kite-edge/kite-edge' 2>/dev/null || true
    i=0
    while [ \$i -lt 30 ]; do
      if ! pgrep -x kite-edge >/dev/null 2>&1; then break; fi
      sleep 0.1
      i=\$((i + 1))
    done
    pkill -KILL -x kite-edge 2>/dev/null || true
    rm -f '${DEVICE_DIR}/.stop_watchdog'
  " || true
}

if [[ "${ACTION}" == "stop" ]]; then
  echo "=== Stopping KiteEdge on Android device ==="
  stop_device_daemon
  adb forward --remove "tcp:${PORT}" >/dev/null 2>&1 || true
  echo "KiteEdge stopped cleanly. All data preserved in ${DEVICE_DIR}/data/"
  exit 0
fi

for bin in node npm go curl tar sha256sum; do
  if ! command -v "${bin}" >/dev/null 2>&1; then
    echo "Error: '${bin}' is required in PATH." >&2
    exit 1
  fi
done

echo "=== [1/6] Inspecting connected Android device ==="
DEVICE_MODEL="$(adb shell -n getprop ro.product.model | tr -d '\r\n')"
DEVICE_ANDROID="$(adb shell -n getprop ro.build.version.release | tr -d '\r\n')"
DEVICE_ABI="$(adb shell -n uname -m | tr -d '\r\n')"
case "${DEVICE_ABI}" in
  aarch64|arm64) GOARCH_TARGET="arm64"; KITE_TARGET="aarch64-unknown-linux-musl" ;;
  x86_64|amd64) GOARCH_TARGET="amd64"; KITE_TARGET="x86_64-unknown-linux-musl" ;;
  *) echo "Warning: Unrecognized arch '${DEVICE_ABI}', defaulting to arm64"; GOARCH_TARGET="arm64"; KITE_TARGET="aarch64-unknown-linux-musl" ;;
esac
echo "Connected: ${DEVICE_MODEL} (Android ${DEVICE_ANDROID}, arch=${DEVICE_ABI} -> GOARCH=${GOARCH_TARGET})"

echo "=== [2/6] Building React PWA frontend & static Go binary (${GOARCH_TARGET}) ==="
cd "${REPO_ROOT}/web"
if [[ ! -d "${REPO_ROOT}/web/node_modules" ]]; then
  npm install
fi
npm run build

rm -rf "${REPO_ROOT}/cmd/kite-edge/web"
mkdir -p "${REPO_ROOT}/cmd/kite-edge/web"
cp -R "${REPO_ROOT}/web/dist/." "${REPO_ROOT}/cmd/kite-edge/web/"

mkdir -p "${REPO_ROOT}/dist-bin/${GOARCH_TARGET}"
cd "${REPO_ROOT}"
CGO_ENABLED=0 GOOS=linux GOARCH="${GOARCH_TARGET}" go build -ldflags="-s -w" -o "${REPO_ROOT}/dist-bin/${GOARCH_TARGET}/kite-edge" ./cmd/kite-edge

echo "=== [3/6] Downloading & verifying Zerodha kite CLI (${KITE_TARGET}) ==="
KITE_LOCAL="${REPO_ROOT}/dist-bin/${GOARCH_TARGET}/kite"
if [[ ! -x "${KITE_LOCAL}" ]]; then
  RELEASES="https://github.com/zerodha/kite-cli/releases"
  if [[ -n "${KITE_VERSION:-}" ]]; then
    TAG="v${KITE_VERSION#v}"
  else
    LATEST_URL="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "${RELEASES}/latest")"
    TAG="${LATEST_URL##*/}"
  fi
  ARCHIVE="kite-${TAG#v}-${KITE_TARGET}.tar.gz"
  TMPDIR_DL="$(mktemp -d)"
  trap 'rm -rf "${TMPDIR_DL}"' EXIT

  curl -fsSL "${RELEASES}/download/${TAG}/${ARCHIVE}" -o "${TMPDIR_DL}/${ARCHIVE}"
  curl -fsSL "${RELEASES}/download/${TAG}/checksums.txt" -o "${TMPDIR_DL}/checksums.txt"
  EXPECTED="$(awk -v name="${ARCHIVE}" '$2 == name || $2 == "*" name {print $1; found=1} END {if (!found) exit 1}' "${TMPDIR_DL}/checksums.txt")"
  ACTUAL="$(sha256sum "${TMPDIR_DL}/${ARCHIVE}" | awk '{print $1}')"
  if [[ "${EXPECTED}" != "${ACTUAL}" ]]; then
    echo "Error: SHA-256 mismatch for ${ARCHIVE}!" >&2
    exit 1
  fi
  echo "Verified ${ARCHIVE} (${TAG}) SHA-256: ${ACTUAL}"
  tar -xzf "${TMPDIR_DL}/${ARCHIVE}" -C "${TMPDIR_DL}" kite
  install -m 755 "${TMPDIR_DL}/kite" "${KITE_LOCAL}"
else
  echo "Using cached ${KITE_LOCAL}"
fi

echo "=== [4/6] Pushing binaries & watchdog to ${DEVICE_DIR} (preserving data/) ==="
adb shell -n "mkdir -p '${DEVICE_DIR}/data' '${DEVICE_DIR}/logs'"
stop_device_daemon
sleep 0.2

# Lightweight restart watchdog with automatic log rotation (>2 MB) — runs cleanly under sh on Android.
WATCHDOG_LOCAL="$(mktemp)"
cat <<'WEOF' > "${WATCHDOG_LOCAL}"
#!/system/bin/sh
DIR="/data/local/tmp/kite-edge"
LOG="${DIR}/logs/kite-edge.log"
MAX_BYTES=2097152
echo "$$" > "${DIR}/watchdog.pid"

rotate_log() {
  if [ -f "${LOG}" ]; then
    size=$(wc -c < "${LOG}" 2>/dev/null || echo 0)
    if [ "${size}" -gt "${MAX_BYTES}" ]; then
      mv -f "${LOG}" "${LOG}.1" 2>/dev/null || true
    fi
  fi
}

while true; do
  if [ -f "${DIR}/.stop_watchdog" ]; then
    exit 0
  fi
  rotate_log
  echo "[watchdog $(date -Iseconds 2>/dev/null || date)] starting kite-edge $*" >> "${LOG}"
  "${DIR}/kite-edge" "$@" >> "${LOG}" 2>&1
  code=$?
  echo "[watchdog $(date -Iseconds 2>/dev/null || date)] kite-edge exited (${code})" >> "${LOG}"
  if [ -f "${DIR}/.stop_watchdog" ]; then
    exit 0
  fi
  sleep 3
done
WEOF

adb push "${REPO_ROOT}/dist-bin/${GOARCH_TARGET}/kite-edge" "${DEVICE_DIR}/kite-edge" >/dev/null
adb push "${KITE_LOCAL}" "${DEVICE_DIR}/kite" >/dev/null
adb push "${WATCHDOG_LOCAL}" "${DEVICE_DIR}/watchdog.sh" >/dev/null
rm -f "${WATCHDOG_LOCAL}"
adb shell -n "chmod +x '${DEVICE_DIR}/kite-edge' '${DEVICE_DIR}/kite' '${DEVICE_DIR}/watchdog.sh'"

echo "=== [5/6] Configuring Access PIN & Android keep-alive rules ==="
if [[ -n "${PIN_ARG}" ]]; then
  ACCESS_PIN="$(adb shell -n "'${DEVICE_DIR}/kite-edge' --data-dir '${DEVICE_DIR}/data' --set-pin '${PIN_ARG}'" | tr -d '\r\n')"
else
  ACCESS_PIN="$(adb shell -n "'${DEVICE_DIR}/kite-edge' --data-dir '${DEVICE_DIR}/data' --print-pin" | tr -d '\r\n')"
fi

# Prevent Android Doze, Phantom Process Killer (Android 12+), and Wi-Fi sleep from killing the daemon.
if [[ "${KEEP_ALIVE}" -eq 1 ]]; then
  adb shell -n "
    dumpsys deviceidle disable >/dev/null 2>&1 || true
    settings put global settings_enable_monitor_phantom_procs false >/dev/null 2>&1 || true
    device_config set_sync_disabled_for_tests persistent >/dev/null 2>&1 || true
    device_config put activity_manager max_phantom_processes 2147483647 >/dev/null 2>&1 || true
    settings put global wifi_sleep_policy 2 >/dev/null 2>&1 || true
    cmd power set-fixed-performance-mode-enabled true >/dev/null 2>&1 || true
  "
  echo "Applied Android keep-alive settings (Doze disabled, Phantom Process Killer disabled, Wi-Fi always-on)."
fi

echo "=== [6/6] Starting KiteEdge daemon (${MODE} mode, DRY-RUN SAFE) ==="
adb shell -n ": > '${DEVICE_DIR}/logs/kite-edge.log'"

EXTRA_FLAGS="--data-dir '${DEVICE_DIR}/data' --local ':${PORT}' --kite-bin '${DEVICE_DIR}/kite'"
if [[ "${MODE}" == "tailscale" ]]; then
  EXTRA_FLAGS="${EXTRA_FLAGS} --tailscale --hostname '${HOSTNAME_VAL}'"
elif [[ "${MODE}" == "funnel" ]]; then
  EXTRA_FLAGS="${EXTRA_FLAGS} --funnel --hostname '${HOSTNAME_VAL}'"
fi

ENV_PREFIX="KITEEDGE_HOSTNAME='${HOSTNAME_VAL}'"
if [[ -n "${TS_KEY}" ]]; then
  ENV_PREFIX="${ENV_PREFIX} TS_AUTHKEY='${TS_KEY}'"
fi

adb shell -n "${ENV_PREFIX} setsid nohup sh '${DEVICE_DIR}/watchdog.sh' ${EXTRA_FLAGS} </dev/null >/dev/null 2>&1 &"

# Detect device Wi-Fi LAN IP for fallback URL (toybox-safe: no awk dependency).
PHONE_IP="$(adb shell -n "ip -4 addr show wlan0 2>/dev/null | sed -n 's/.*inet \([0-9.]*\).*/\1/p' | head -n1" | tr -d '\r\n' || true)"
LAN_URL="http://${PHONE_IP:-<phone-ip>}:${PORT}"

# Set up USB ADB forward for instant laptop convenience.
adb forward "tcp:${PORT}" "tcp:${PORT}" >/dev/null 2>&1 || true

FINAL_TS_URL=""
if [[ "${MODE}" == "tailscale" || "${MODE}" == "funnel" ]]; then
  PRINTED_LOGIN=0
  for _ in $(seq 1 90); do
    LOG_TEXT="$(adb shell -n "cat '${DEVICE_DIR}/logs/kite-edge.log' 2>/dev/null || true" | tr -d '\r')"
    READY_LINE="$(printf '%s\n' "${LOG_TEXT}" | grep -E 'KiteEdge listening (publicly \(Funnel\)|via tsnet) on https://' | tail -n 1 || true)"
    if [[ -n "${READY_LINE}" ]]; then
      FINAL_TS_URL="$(printf '%s' "${READY_LINE}" | grep -oE 'https://[^[:space:]]+' | head -n 1)"
      break
    fi
    if [[ "${PRINTED_LOGIN}" -eq 0 ]]; then
      LOGIN_URL="$(printf '%s\n' "${LOG_TEXT}" | grep -oE 'https://login\.tailscale\.com/a/[^[:space:]]+' | head -n 1 || true)"
      if [[ -n "${LOGIN_URL}" ]]; then
        PRINTED_LOGIN=1
        echo ""
        echo "Tailscale approval required — open this link once in your browser:"
        echo "  ${LOGIN_URL}"
        echo "Waiting for approval (tip: pass --ts-authkey tskey-auth-... next time for unattended setup)..."
      fi
    fi
    sleep 1
  done
else
  for _ in $(seq 1 20); do
    if curl -m 2 -sf "http://127.0.0.1:${PORT}/api/healthz" >/dev/null 2>&1; then
      break
    fi
    sleep 0.5
  done
fi

cat <<EOF

========================================================================
KiteEdge is LIVE on ${DEVICE_MODEL} (Android ${DEVICE_ANDROID}, ${DEVICE_ABI})!

  Safety Lock:        DRY-RUN ENABLED (no real orders possible)
  Access PIN:         ${ACCESS_PIN}
  USB Forward URL:    http://127.0.0.1:${PORT}
  Home Wi-Fi LAN URL: ${LAN_URL}
EOF
if [[ -n "${FINAL_TS_URL}" ]]; then
  echo "  Tailscale HTTPS:    ${FINAL_TS_URL}"
fi
cat <<EOF
  Persistent Data:    ${DEVICE_DIR}/data/
  Daemon Logs:        ${DEVICE_DIR}/logs/kite-edge.log

  Tip: Keep the phone plugged into a charger and disable battery saver
  for uninterrupted 24/7 operation. Unplug USB anytime after setup!

  To expose outside home Wi-Fi (Tailscale / public HTTPS):
    ./scripts/deploy-android.sh --tailscale
    ./scripts/deploy-android.sh --public --pin YOUR_STRONG_PIN

  To stop anytime:    ./scripts/deploy-android.sh --stop
========================================================================
EOF
