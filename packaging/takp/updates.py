#!/usr/bin/env python3
"""The database updates of the TAKP pack.

TAKP's server does not update its database by itself. The launcher runs these
SQL files, in this order, on a world that has not had them. Add new ones at the
end: the name is how a world remembers what it had, so it never changes.

    updates.py stage <Servertakp checkout> <output folder>
"""
import json
import pathlib
import shutil
import sys

HERE = pathlib.Path(__file__).resolve().parent


def column(table, name):
    return ("SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=DATABASE() "
            f"AND TABLE_NAME='{table}' AND COLUMN_NAME='{name}'")


def bots(version):
    return f"SELECT COUNT(*) FROM takp_bot_schema WHERE version={version}"


# (name, file in Servertakp or beside this one, query that says a world has it)
UPDATES = [
    ("2025_05_26_player_event_logging", "utils/sql/git/required/2025_05_26_Add_Detail_Player_Event_Logging.sql",
     column("player_event_log_settings", "etl_enabled")),
    ("2025_07_05_player_event_logs", "utils/sql/git/required/2025_07_05_player_event_logs_table.sql",
     "SELECT COUNT(*) FROM information_schema.STATISTICS WHERE TABLE_SCHEMA=DATABASE() "
     "AND TABLE_NAME='player_event_logs' AND INDEX_NAME='idx_event_type_char_id'"),
] + [
    (f"player_bots_{path[:3]}", "utils/sql/player_bots/" + path, bots(int(path[:3]))) for path in (
        "001_bot_records.sql", "002_bot_runtime.sql", "003_bot_spell_state.sql", "004_bot_features.sql",
        "005_bot_configuration.sql", "006_bot_abilities.sql", "007_bot_name_reservations.sql", "008_bot_groups.sql",
        "009_bot_formation.sql", "010_bot_formation_modes.sql", "011_bot_keep_pace.sql")
] + [
    ("multieq_login_server", "login_server.sql", None),
]


def stage(source, out):
    out.mkdir(parents=True, exist_ok=True)
    listing = []
    for name, file, query in UPDATES:
        src = HERE / file if "/" not in file else source / file
        shutil.copyfile(src, out / (name + ".sql"))
        entry = {"name": name, "file": name + ".sql"}
        if query:
            entry["appliedIf"] = query
        listing.append(entry)
    known = {pathlib.Path(file).name for _, file, _ in UPDATES}
    # The bot updates come as a set; a new one that is not listed would leave
    # worlds without it.
    for folder in ("utils/sql/player_bots",):
        for path in sorted((source / folder).glob("[0-9]*.sql")):
            if path.name not in known:
                sys.exit(f"::error::{folder}/{path.name} is new: add it to packaging/takp/updates.py")
    (out / "updates.json").write_text(json.dumps(listing, indent=2) + "\n")


if __name__ == "__main__":
    if len(sys.argv) != 4 or sys.argv[1] != "stage":
        sys.exit(__doc__)
    stage(pathlib.Path(sys.argv[2]), pathlib.Path(sys.argv[3]))
