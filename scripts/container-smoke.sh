#!/usr/bin/env bash
# SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
# SPDX-License-Identifier: Apache-2.0
#
# Builds the image and runs compose.yaml on SQLite, then on Postgres. Each run
# claims the login, replaces the container and checks the login is still there.
#
# It works on a copy of compose.yaml under its own project name, so it
# never reads the checkout's .env or touches a stack started with `make up`.

set -euo pipefail
# The shell wins over $WORK/.env when compose fills in compose.yaml.
unset RABBITHOLE_DB RABBITHOLE_DB_PASSWORD RABBITHOLE_PORT RABBITHOLE_VERSION COMPOSE_PROFILES RABBITHOLE_ALLOWED_HOSTS

cd "$(dirname "$0")/.."
PORT="${SMOKE_PORT:-18080}"
PROJECT=rabbithole-smoke
WORK="$(mktemp -d)"

compose() { docker compose --project-directory "$WORK" -f "$WORK/compose.yaml" -p "$PROJECT" "$@"; }
cleanup() {
	compose --profile '*' down --volumes >/dev/null 2>&1 || true
	rm -rf "$WORK"
}
trap cleanup EXIT

ready() {
	for _ in $(seq 60); do
		if curl --silent --fail "http://127.0.0.1:$PORT/readyz" >/dev/null; then
			return 0
		fi
		sleep 0.5
	done
	echo "not ready after 30s; logs follow" >&2
	compose logs >&2
	return 1
}

random() { od -An -N12 -tx1 /dev/urandom | tr -d ' \n'; }

# run NAME: the store named by $WORK/.env survives a replaced container.
run() {
	echo "==> $1"
	random | compose run --rm -T rabbithole auth reset --username smoke --password-stdin
	compose up --detach --no-build
	ready
	compose --profile '*' down
	compose up --detach --no-build
	ready
	compose run --rm -T rabbithole auth status | grep --quiet 'login: on, user smoke'
	# /data survives too, so ask Postgres itself that the login went there.
	if [ "$1" = postgres ]; then
		compose exec -T postgres psql -U rabbithole -d rabbithole -tAc 'SELECT username FROM auth' |
			grep --quiet --line-regexp smoke
	fi
	compose --profile '*' down --volumes
	echo "==> $1 ok"
}

cp compose.yaml "$WORK/compose.yaml"
docker build --tag ghcr.io/danielblei/rabbithole:smoke .

cat >"$WORK/.env" <<-EOF_ENV
	RABBITHOLE_VERSION=smoke
	RABBITHOLE_PORT=$PORT
EOF_ENV
compose --profile '*' config --quiet
run sqlite

# The password ends in what a URL and compose would each trip on.
cat >>"$WORK/.env" <<-EOF_ENV
	COMPOSE_PROFILES=postgres
	RABBITHOLE_DB=postgres://rabbithole@postgres:5432/rabbithole?sslmode=disable
	RABBITHOLE_DB_PASSWORD='$(random)\$X#@/'
EOF_ENV
run postgres
