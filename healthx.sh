#!/usr/bin/env bash
set -Eeuo pipefail

# ============================================================================
# InvestNet HealthX Service Manager
# ============================================================================
# Single script to setup and run HealthX direct-session inspector service.
# Commands:
#   init      - build binary + create/check wallets in keyring
#   pg-up     - start local postgres in docker
#   pg-down   - stop local postgres docker service
#   start     - start HealthX in background and write logs to file
#   stop      - stop HealthX process
#   restart   - restart HealthX process
#   status    - show process status + quick API check + recent logs
#   logs      - tail logs
#   wallets   - list configured wallet addresses
#   inspect   - run on-demand inspect API call for one node address
#   clean     - stop service and remove HealthX home dir
# ============================================================================

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
APP_NAME="investnet-dvpnhealthx"
BIN_PATH="${SCRIPT_DIR}/bin/${APP_NAME}"

# Runtime defaults (override via env vars before running the script)
HX_HOME="${HX_HOME:-${HOME}/.investnet-dvpnhealthx}"
HX_LOG_DIR="${HX_HOME}/logs"
HX_LOG_FILE="${HX_LOG_DIR}/healthx.log"
HX_PID_FILE="${HX_HOME}/healthx.pid"

CHAIN_RPC="${CHAIN_RPC:-https://tendermint.devnet.invest.net:443}"
CHAIN_ID="${CHAIN_ID:-investnet_7031-1}"
HX_API_ADDR="${HX_API_ADDR:-:8080}"
HX_BATCH_SIZE="${HX_BATCH_SIZE:-2}"
HX_WALLETS="${HX_WALLETS:-healthx-1,healthx-2}"
HX_KEYRING_BACKEND="${HX_KEYRING_BACKEND:-test}"
HX_KEYRING_NAME="${HX_KEYRING_NAME:-investnet}"
TX_GAS_PRICES="${TX_GAS_PRICES:-100000invst}"
TX_GAS_ADJUSTMENT="${TX_GAS_ADJUSTMENT:-1.15}"
HX_LOG_LEVEL="${HX_LOG_LEVEL:-info}"

INVESTNETD_BIN="${INVESTNETD_BIN:-/data/start/Investnet/invst-main-devnet/investnet-blockchain/build/investnetd}"
POSTGRES_COMPOSE_FILE="${POSTGRES_COMPOSE_FILE:-${SCRIPT_DIR}/deploy/docker-compose.postgres.yml}"
HX_POSTGRES_URI="${HX_POSTGRES_URI:-postgres://postgres:postgres@localhost:5432/healthx?sslmode=disable}"
HX_POSTGRES_MAX_OPEN_CONNS="${HX_POSTGRES_MAX_OPEN_CONNS:-20}"
HX_POSTGRES_MAX_IDLE_CONNS="${HX_POSTGRES_MAX_IDLE_CONNS:-5}"
HX_POSTGRES_CONN_MAX_LIFETIME="${HX_POSTGRES_CONN_MAX_LIFETIME:-30m}"

log() { echo "[INFO]  $(date +'%Y-%m-%d %H:%M:%S') - $*"; }
err() { echo "[ERROR] $(date +'%Y-%m-%d %H:%M:%S') - $*" >&2; }
die() { err "$*"; exit 1; }

trim() {
	local s="$1"
	s="${s#"${s%%[![:space:]]*}"}"
	s="${s%"${s##*[![:space:]]}"}"
	echo "$s"
}

get_wallets() {
	local raw
	IFS=',' read -r -a raw <<< "$HX_WALLETS"
	local out=()
	local item
	for item in "${raw[@]}"; do
		item="$(trim "$item")"
		[[ -z "$item" ]] && continue
		out+=("$item")
	done
	if [[ "${#out[@]}" -eq 0 ]]; then
		die "HX_WALLETS is empty. Example: HX_WALLETS='hx-1,hx-2,hx-3'"
	fi
	echo "${out[*]}"
}

primary_wallet() {
	local wallets
	wallets="$(get_wallets)"
	echo "${wallets%% *}"
}

ensure_investnetd_bin() {
	if [[ -x "$INVESTNETD_BIN" ]]; then
		return 0
	fi

	if command -v investnetd >/dev/null 2>&1; then
		INVESTNETD_BIN="$(command -v investnetd)"
		return 0
	fi

	die "investnetd binary not found. Set INVESTNETD_BIN or build install investnetd first."
}

ensure_binary() {
	if [[ -x "$BIN_PATH" ]]; then
		return 0
	fi
	log "HealthX binary not found. Building..."
	cmd_build
}

cmd_build() {
	command -v go >/dev/null 2>&1 || die "go is not installed"
	mkdir -p "${SCRIPT_DIR}/bin"
	(
		cd "$SCRIPT_DIR"
		go build -o "$BIN_PATH" main.go
	)
	log "Built ${BIN_PATH}"
}

wallet_exists() {
	local name="$1"
	"$INVESTNETD_BIN" keys show "$name" \
		--keyring-backend "$HX_KEYRING_BACKEND" \
		--home "$HX_HOME" \
		-a >/dev/null 2>&1
}

wallet_addr() {
	local name="$1"
	"$INVESTNETD_BIN" keys show "$name" \
		--keyring-backend "$HX_KEYRING_BACKEND" \
		--home "$HX_HOME" \
		-a
}

ensure_wallets() {
	ensure_investnetd_bin
	local wallets
	wallets="$(get_wallets)"
	local name
	for name in $wallets; do
		if wallet_exists "$name"; then
			log "Wallet exists: ${name}"
			continue
		fi
		log "Creating wallet: ${name}"
		"$INVESTNETD_BIN" keys add "$name" \
			--keyring-backend "$HX_KEYRING_BACKEND" \
			--home "$HX_HOME"
	done
}

require_wallets_exist() {
	ensure_investnetd_bin
	local wallets
	wallets="$(get_wallets)"
	local name
	for name in $wallets; do
		wallet_exists "$name" || die "Wallet '$name' is missing. Run '$0 init' first."
	done
}

is_running() {
	if [[ ! -f "$HX_PID_FILE" ]]; then
		return 1
	fi
	local pid
	pid="$(cat "$HX_PID_FILE" 2>/dev/null || true)"
	[[ -z "$pid" ]] && return 1
	kill -0 "$pid" 2>/dev/null
}

api_base() {
	local host port
	port="${HX_API_ADDR##*:}"
	host="${HX_API_ADDR%:*}"
	if [[ "$host" == "$HX_API_ADDR" || -z "$host" || "$host" == "0.0.0.0" || "$host" == "::" ]]; then
		host="127.0.0.1"
	fi
	echo "http://${host}:${port}"
}

print_config() {
	echo "=== HealthX Config ==="
	echo "SCRIPT_DIR          : $SCRIPT_DIR"
	echo "BIN_PATH            : $BIN_PATH"
	echo "HX_HOME             : $HX_HOME"
	echo "HX_API_ADDR         : $HX_API_ADDR"
	echo "CHAIN_RPC           : $CHAIN_RPC"
	echo "CHAIN_ID            : $CHAIN_ID"
	echo "HX_WALLETS          : $HX_WALLETS"
	echo "HX_BATCH_SIZE       : $HX_BATCH_SIZE"
	echo "HX_KEYRING_BACKEND  : $HX_KEYRING_BACKEND"
	echo "HX_KEYRING_NAME     : $HX_KEYRING_NAME"
	echo "TX_GAS_PRICES       : $TX_GAS_PRICES"
	echo "TX_GAS_ADJUSTMENT   : $TX_GAS_ADJUSTMENT"
	echo "HX_POSTGRES_URI     : $HX_POSTGRES_URI"
	echo "PG_MAX_OPEN_CONNS   : $HX_POSTGRES_MAX_OPEN_CONNS"
	echo "PG_MAX_IDLE_CONNS   : $HX_POSTGRES_MAX_IDLE_CONNS"
	echo "PG_CONN_MAX_LIFETIME: $HX_POSTGRES_CONN_MAX_LIFETIME"
	echo "LOG_FILE            : $HX_LOG_FILE"
	echo "======================"
}

cmd_init() {
	mkdir -p "$HX_HOME" "$HX_LOG_DIR"
	cmd_build
	ensure_wallets
	print_config
	cmd_wallets
	log "Init complete. Fund these wallet addresses, then run: $0 start"
}

cmd_pg_up() {
	command -v docker >/dev/null 2>&1 || die "docker is required"
	[[ -f "$POSTGRES_COMPOSE_FILE" ]] || die "compose file not found: $POSTGRES_COMPOSE_FILE"

	if docker compose version >/dev/null 2>&1; then
		docker compose -f "$POSTGRES_COMPOSE_FILE" up -d
	else
		command -v docker-compose >/dev/null 2>&1 || die "docker compose or docker-compose is required"
		docker-compose -f "$POSTGRES_COMPOSE_FILE" up -d
	fi

	log "Postgres is starting. URI: ${HX_POSTGRES_URI}"
}


cmd_pg_down() {
	command -v docker >/dev/null 2>&1 || die "docker is required"
	[[ -f "$POSTGRES_COMPOSE_FILE" ]] || die "compose file not found: $POSTGRES_COMPOSE_FILE"

	if docker compose version >/dev/null 2>&1; then
		docker compose -f "$POSTGRES_COMPOSE_FILE" down
	else
		command -v docker-compose >/dev/null 2>&1 || die "docker compose or docker-compose is required"
		docker-compose -f "$POSTGRES_COMPOSE_FILE" down
	fi

	log "Postgres stopped."
}

cmd_start() {
	mkdir -p "$HX_HOME" "$HX_LOG_DIR"
	ensure_binary
	require_wallets_exist

	if is_running; then
		log "HealthX already running with PID $(cat "$HX_PID_FILE")"
		return 0
	fi

	local from_name
	from_name="$(primary_wallet)"

	log "Starting HealthX..."
	nohup "$BIN_PATH" \
		--home "$HX_HOME" \
		--log.format text \
		--log.level "$HX_LOG_LEVEL" \
		serve \
		--api.addr "$HX_API_ADDR" \
		--batch-size "$HX_BATCH_SIZE" \
		--wallets "$HX_WALLETS" \
		--keyring.backend "$HX_KEYRING_BACKEND" \
		--keyring.name "$HX_KEYRING_NAME" \
		--rpc.addrs "$CHAIN_RPC" \
		--rpc.chain-id "$CHAIN_ID" \
		--postgres.uri "$HX_POSTGRES_URI" \
		--postgres.max-open-conns "$HX_POSTGRES_MAX_OPEN_CONNS" \
		--postgres.max-idle-conns "$HX_POSTGRES_MAX_IDLE_CONNS" \
		--postgres.conn-max-lifetime "$HX_POSTGRES_CONN_MAX_LIFETIME" \
		--tx.from-name "$from_name" \
		--tx.gas-prices "$TX_GAS_PRICES" \
		--tx.gas-adjustment "$TX_GAS_ADJUSTMENT" \
		>"$HX_LOG_FILE" 2>&1 &

	local pid=$!
	echo "$pid" > "$HX_PID_FILE"
	sleep 2

	if ! kill -0 "$pid" 2>/dev/null; then
		err "HealthX failed to start. Recent logs:"
		tail -n 80 "$HX_LOG_FILE" || true
		exit 1
	fi

	log "HealthX started. PID=${pid}"
	log "API base: $(api_base)"
	log "Logs: $HX_LOG_FILE"
}

cmd_stop() {
	if ! is_running; then
		log "HealthX is not running."
		rm -f "$HX_PID_FILE"
		return 0
	fi

	local pid
	pid="$(cat "$HX_PID_FILE")"
	log "Stopping HealthX (PID=${pid})..."
	kill "$pid" 2>/dev/null || true

	for _ in {1..20}; do
		if kill -0 "$pid" 2>/dev/null; then
			sleep 0.5
			continue
		fi
		rm -f "$HX_PID_FILE"
		log "Stopped."
		return 0
	done

	err "Process did not stop gracefully, sending SIGKILL."
	kill -9 "$pid" 2>/dev/null || true
	rm -f "$HX_PID_FILE"
	log "Stopped."
}

cmd_status() {
	print_config
	if is_running; then
		log "Service status: RUNNING (PID=$(cat "$HX_PID_FILE"))"
	else
		log "Service status: STOPPED"
	fi

	echo ""
	echo "=== API Quick Check (chain active list) ==="
	if command -v curl >/dev/null 2>&1; then
		curl -sS --max-time 5 "$(api_base)/nodes" || echo "API not responding"
		echo ""
	else
		echo "curl is not installed"
	fi

	echo ""
	echo "=== API Quick Check (db latest) ==="
	if command -v curl >/dev/null 2>&1; then
		curl -sS --max-time 5 "$(api_base)/health/nodes?limit=5" || echo "DB endpoint not responding"
		echo ""
	else
		echo "curl is not installed"
	fi

	echo ""
	echo "=== Recent Logs ==="
	tail -n 40 "$HX_LOG_FILE" 2>/dev/null || echo "No log file yet."
}

cmd_logs() {
	mkdir -p "$HX_LOG_DIR"
	touch "$HX_LOG_FILE"
	tail -n "${1:-80}" -f "$HX_LOG_FILE"
}

cmd_wallets() {
	require_wallets_exist
	echo "=== Wallet Addresses (${HX_KEYRING_BACKEND}, home=${HX_HOME}) ==="
	local wallets
	wallets="$(get_wallets)"
	local name
	for name in $wallets; do
		printf "%-20s %s\n" "$name" "$(wallet_addr "$name")"
	done
}

cmd_inspect() {
	local node_addr="${1:-}"
	[[ -z "$node_addr" ]] && die "Usage: $0 inspect <node_bech32_addr>"
	command -v curl >/dev/null 2>&1 || die "curl is required for inspect command"
	curl -sS -X POST "$(api_base)/nodes" \
		-H "Content-Type: application/json" \
		-d "{\"addr\":\"${node_addr}\"}"
	echo ""
}

cmd_clean() {
	cmd_stop
	rm -rf "$HX_HOME"
	log "Removed HealthX home directory: $HX_HOME"
}

cmd_help() {
	cat <<EOF
InvestNet HealthX Service Manager

Usage: $0 {init|build|pg-up|pg-down|start|stop|restart|status|logs|wallets|inspect|clean}

Commands:
  init            Build binary, create/check wallets, print addresses
  build           Build HealthX binary
  pg-up           Start postgres docker service
  pg-down         Stop postgres docker service
  start           Start HealthX in background
  stop            Stop HealthX
  restart         Restart HealthX
  status          Show status, quick API check, recent logs
  logs [N]        Tail HealthX logs (default last N=80 lines)
  wallets         Print configured wallet addresses
  inspect <addr>  Call manual inspect API for one node address
  clean           Stop and remove HX_HOME directory

Main env vars:
  CHAIN_RPC, CHAIN_ID, HX_HOME, HX_API_ADDR, HX_WALLETS,
  HX_BATCH_SIZE, HX_KEYRING_BACKEND, HX_KEYRING_NAME,
  TX_GAS_PRICES, TX_GAS_ADJUSTMENT, HX_LOG_LEVEL, INVESTNETD_BIN,
  HX_POSTGRES_URI, HX_POSTGRES_MAX_OPEN_CONNS, HX_POSTGRES_MAX_IDLE_CONNS,
  HX_POSTGRES_CONN_MAX_LIFETIME, POSTGRES_COMPOSE_FILE

Example (devnet):
  export CHAIN_RPC="https://tendermint.devnet.invest.net:443"
  export CHAIN_ID="investnet_7031-1"
  export HX_HOME="/tmp/hx-devnet-home"
  export HX_WALLETS="hx1,hx2,hx3"
  $0 pg-up
  $0 init
  $0 start
  $0 status
  $0 logs
EOF
}

case "${1:-help}" in
init)      shift; cmd_init "$@" ;;
build)     shift; cmd_build "$@" ;;
pg-up)     shift; cmd_pg_up "$@" ;;
pg-down)   shift; cmd_pg_down "$@" ;;
start)     shift; cmd_start "$@" ;;
stop)      shift; cmd_stop "$@" ;;
restart)   shift; cmd_stop; cmd_start "$@" ;;
status)    shift; cmd_status "$@" ;;
logs)      shift; cmd_logs "$@" ;;
wallets)   shift; cmd_wallets "$@" ;;
inspect)   shift; cmd_inspect "$@" ;;
clean)     shift; cmd_clean "$@" ;;
help|-h|--help) cmd_help ;;
*)         cmd_help; exit 1 ;;
esac
