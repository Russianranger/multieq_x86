#!/usr/bin/env bash
# The TAKP starter world as one SQL file, made from the parts in Servertakp:
# the world, the empty player and login tables, the data tables, and then the
# updates the launcher would otherwise run (packaging/takp/updates.py).
#
# Usage: database.sh <Servertakp checkout> <mariadb folder> <output folder>
# Do not run it as root: MariaDB refuses to.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=pins.env
source "$here/pins.env"
src=$(cd "${1:?Servertakp checkout}" && pwd)
db=$(cd "${2:?mariadb folder}" && pwd)
out=$(mkdir -p "${3:?output folder}" && cd "$3" && pwd)
work=$(mktemp -d)
pid=
trap '[ -n "$pid" ] && kill "$pid" 2>/dev/null; wait 2>/dev/null; rm -rf "$work"' EXIT

seed="$src/utils/sql/database_full/alkabor_latest.zip"
echo "$TAKP_SEED_SHA256  $seed" | sha256sum -c -
mkdir "$work/seed"
unzip -qj "$seed" -d "$work/seed"

setup="$db/scripts/mariadb-install-db"
"$setup" --no-defaults --basedir="$db" --datadir="$work/data" --auth-root-authentication-method=normal \
	--skip-test-db --skip-name-resolve --force > "$work/setup.log" 2>&1 || { cat "$work/setup.log"; exit 1; }
"$db/bin/mariadbd" --no-defaults --basedir="$db" --datadir="$work/data" --socket="$work/sock" --skip-networking \
	--pid-file="$work/pid" --innodb-flush-log-at-trx-commit=0 > "$work/server.log" 2>&1 &
pid=$!
run() { "$db/bin/mariadb" --no-defaults --socket="$work/sock" --user=root "$@"; }
for _ in $(seq 60); do
	run -e 'SELECT 1' > /dev/null 2>&1 && break
	kill -0 "$pid" 2>/dev/null || { cat "$work/server.log"; exit 1; }
	sleep 1
done

run -e 'CREATE DATABASE takp CHARACTER SET utf8mb4'
# The order of its own readme. drop_system.sql, which is for upgrades, is left
# out on purpose.
for part in alkabor_ player_tables_ login_tables_ data_tables_; do
	files=("$work/seed/$part"[0-9]*.sql)
	if [ ${#files[@]} != 1 ] || [ ! -s "${files[0]}" ]; then
		echo "::error::the seed must have exactly one $part file" >&2
		exit 1
	fi
	echo "Loading $(basename "${files[0]}")"
	run takp < "${files[0]}"
done

python3 "$here/updates.py" stage "$src" "$work/updates"
run takp -e "CREATE TABLE multieq_updates (name varchar(190) CHARACTER SET ascii NOT NULL PRIMARY KEY, applied_at timestamp NOT NULL DEFAULT current_timestamp()) ENGINE=InnoDB"
python3 -c 'import json,sys; print("\n".join(u["name"] for u in json.load(open(sys.argv[1]))))' "$work/updates/updates.json" > "$work/names"
while read -r name; do
	echo "Update $name"
	run takp < "$work/updates/$name.sql"
	run takp -e "INSERT INTO multieq_updates (name) VALUES ('$name')"
done < "$work/names"

# The fork's own check of its bot tables.
printf '[client]\nsocket=%s\nuser=root\n' "$work/sock" > "$work/client.cnf"
python3 "$src/utils/sql/player_bots/install.py" --database takp --client "$db/bin/mariadb" --defaults-extra-file "$work/client.cnf" --verify

# Every update must also be recognised in a world that has it without a
# record, such as one from TRASC on Android.
python3 - "$work/updates/updates.json" > "$work/checks" <<'PY'
import json, sys
for u in json.load(open(sys.argv[1])):
    if "appliedIf" in u:
        print(u["name"] + "\t" + u["appliedIf"])
PY
while IFS=$'\t' read -r name query; do
	n=$(run --batch --skip-column-names takp -e "$query")
	if [ "${n:-0}" = 0 ]; then
		echo "::error::the check for the update $name does not find it" >&2
		exit 1
	fi
done < "$work/checks"

players=$(run --batch --skip-column-names takp -e 'SELECT (SELECT COUNT(*) FROM character_data)+(SELECT COUNT(*) FROM tblLoginServerAccounts)+(SELECT COUNT(*) FROM account)')
if [ "$players" != 0 ]; then
	echo "::error::the starter world has accounts or characters in it" >&2
	exit 1
fi
"$db/bin/mariadb-dump" --no-defaults --socket="$work/sock" --user=root --single-transaction --routines --events --triggers --hex-blob \
	--skip-dump-date --databases takp > "$work/takp.sql"
tables=$(grep -c '^CREATE TABLE' "$work/takp.sql")
echo "takp.sql: $tables tables, $(du -h "$work/takp.sql" | cut -f1)"
[ "$tables" -gt 150 ]
zip="$out/database-takp-$TAKP_SEED_DATE.zip"
rm -f "$zip"
(cd "$work" && zip -q -X "$zip" takp.sql)
ls -l "$zip"
