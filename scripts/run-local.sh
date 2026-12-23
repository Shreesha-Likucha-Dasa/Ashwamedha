#!/usr/bin/env bash
set -euo pipefail

# Build & run KiteEdge locally on an Ubuntu/Linux laptop.
# Automatically builds the React PWA, embeds it into the static Go binary,
# downloads the official zerodha/kite-cli x86_64-unknown-linux-musl binary
# (with SHA-256 verification), and starts KiteEdge safely in Dry-Run mode.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
export PATH="${HOME}/.local/bin:/usr/local/go/bin:${PATH}"

DATA_DIR="${KITEEDGE_DATA_DIR:-${REPO_ROOT}/data}"
PORT="${KITEEDGE_PORT:-8080}"
MODE="live-dry"
AI_MODE="mock"
SCENARIO=""
REPLAY_DATE="2026-12-22"
PIN_ARG=""
EXTRA_ARGS=()

usage() {
  cat <<'EOF'
Usage: ./scripts/run-local.sh [options]

Options:
  --mode <mode>          live-dry (default), replay, or stress
  --ai <ai-mode>         mock (default, zero-cost) or live (uses Gemini/Claude API key)
  --scenario <name>      flash_crash, vix_surge, whipsaw_chop, ai_outage, or illiquid_exit (for --mode stress)
  --replay-date <date>   YYYY-MM-DD session date for --mode replay (default: 2026-12-22)
  --port <port>          Local HTTP port (default: 8080)
  --data-dir <path>      Self-contained data directory (default: ./data)
  --pin <pin>            Set a custom Access PIN (minimum 4 characters)
  --tailscale            Start embedded Tailscale HTTPS (tsnet) with LAN fallback
  -h, --help             Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --mode) MODE="${2:?missing mode}"; shift 2 ;;
    --ai) AI_MODE="${2:?missing ai mode}"; shift 2 ;;
    --scenario) SCENARIO="${2:?missing scenario}"; shift 2 ;;
    --replay-date) REPLAY_DATE="${2:?missing replay date}"; shift 2 ;;
    --port) PORT="${2:?missing port}"; shift 2 ;;
    --data-dir) DATA_DIR="${2:?missing data-dir}"; shift 2 ;;
    --pin) PIN_ARG="${2:?missing pin}"; shift 2 ;;
    --tailscale) EXTRA_ARGS+=("--tailscale"); shift ;;
    -h|--help) usage; exit 0 ;;
    *) EXTRA_ARGS+=("$1"); shift ;;
  esac
done

for bin in node npm go curl tar sha256sum; do
  if ! command -v "${bin}" >/dev/null 2>&1; then
    echo "Error: '${bin}' is required but not found in PATH." >&2
    exit 1
  fi
done

mkdir -p "${REPO_ROOT}/bin" "${DATA_DIR}"

echo "=== [1/4] Building React PWA frontend ==="
cd "${REPO_ROOT}/web"
if [[ ! -d "${REPO_ROOT}/web/node_modules" ]]; then
  npm install
fi
npm run build

echo "=== [2/4] Embedding frontend into Go binary (CGO_ENABLED=0) ==="
rm -rf "${REPO_ROOT}/cmd/kite-edge/web"
mkdir -p "${REPO_ROOT}/cmd/kite-edge/web"
cp -R "${REPO_ROOT}/web/dist/." "${REPO_ROOT}/cmd/kite-edge/web/"

HOST_ARCH="$(uname -m)"
case "${HOST_ARCH}" in
  x86_64|amd64) GOARCH_LOCAL="amd64"; KITE_TARGET="x86_64-unknown-linux-musl" ;;
  aarch64|arm64) GOARCH_LOCAL="arm64"; KITE_TARGET="aarch64-unknown-linux-musl" ;;
  *) echo "Error: Unsupported host arch '${HOST_ARCH}'" >&2; exit 1 ;;
esac

cd "${REPO_ROOT}"
CGO_ENABLED=0 GOOS=linux GOARCH="${GOARCH_LOCAL}" go build -ldflags="-s -w" -o "${REPO_ROOT}/bin/kite-edge" ./cmd/kite-edge

echo "=== [3/4] Ensuring official Zerodha kite CLI (${KITE_TARGET}) ==="
KITE_BIN="${REPO_ROOT}/bin/kite"
if [[ -x "${KITE_BIN}" ]]; then
  echo "Using cached ${KITE_BIN}"
else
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

  echo "Downloading ${ARCHIVE} (${TAG})..."
  curl -fsSL "${RELEASES}/download/${TAG}/${ARCHIVE}" -o "${TMPDIR_DL}/${ARCHIVE}"
  curl -fsSL "${RELEASES}/download/${TAG}/checksums.txt" -o "${TMPDIR_DL}/checksums.txt"
  EXPECTED="$(awk -v name="${ARCHIVE}" '$2 == name || $2 == "*" name {print $1; found=1} END {if (!found) exit 1}' "${TMPDIR_DL}/checksums.txt")"
  ACTUAL="$(sha256sum "${TMPDIR_DL}/${ARCHIVE}" | awk '{print $1}')"
  if [[ "${EXPECTED}" != "${ACTUAL}" ]]; then
    echo "Error: SHA-256 verification failed for ${ARCHIVE}!" >&2
    exit 1
  fi
  echo "SHA-256 checksum verified: ${ACTUAL}"
  tar -xzf "${TMPDIR_DL}/${ARCHIVE}" -C "${TMPDIR_DL}" kite
  install -m 755 "${TMPDIR_DL}/kite" "${KITE_BIN}"
fi

echo "=== [4/4] Starting KiteEdge (DRY-RUN SAFE) ==="
if [[ -n "${PIN_ARG}" ]]; then
  ACCESS_PIN="$("${REPO_ROOT}/bin/kite-edge" --data-dir "${DATA_DIR}" --set-pin "${PIN_ARG}")"
else
  ACCESS_PIN="$("${REPO_ROOT}/bin/kite-edge" --data-dir "${DATA_DIR}" --print-pin)"
fi

SCENARIO_ARGS=()
if [[ -n "${SCENARIO}" ]]; then
  SCENARIO_ARGS=("--scenario" "${SCENARIO}")
fi

cat <<EOF

========================================================================
KiteEdge is starting locally (DRY-RUN MODE — zero real orders possible)

  Dashboard URL:   http://127.0.0.1:${PORT}
  Access PIN:      ${ACCESS_PIN}
  Data Directory:  ${DATA_DIR}
  Kite CLI Binary: ${KITE_BIN}
  Initial Mode:    ${MODE} (AI=${AI_MODE})

  Press Ctrl+C to stop cleanly.
========================================================================

EOF

exec "${REPO_ROOT}/bin/kite-edge" \
  --data-dir "${DATA_DIR}" \
  --local ":${PORT}" \
  --kite-bin "${KITE_BIN}" \
  --mode "${MODE}" \
  --ai "${AI_MODE}" \
  --replay-date "${REPLAY_DATE}" \
  "${SCENARIO_ARGS[@]}" \
  "${EXTRA_ARGS[@]}"
