# Replay of the Triptych fork repairs on the December release rows

Evidence for the review of Triptych `fix/triptych-reliability-2026-12` at
`bbb9a0b4`. Not part of MultiEQ. Python 3 standard library only.

```sh
# release-peq.sql: unzip release-peq-2026-12-01.zip from any server pack release
python3 review/peq_to_sqlite.py release-peq.sql release.sqlite \
  task_activities data_buckets doors spawn2 spawnentry \
  "items:id=37950,37951,37952,37953,87185,87292,88283" \
  "npc_types:id=21043,85153,216048,277082,279039,279256,294615,294637,294638,294639,294640,392025,392087,393030,393041,394227,401052,408022,408027,408152,408158,409139,413060,414089,416062,448171,705005,999213,2000431,1120001400,1500200076,1500200077,1500200078"
git -C <triptych clone> worktree add /tmp/old ae16ef07
git -C <triptych clone> worktree add /tmp/new bbb9a0b4
python3 review/emulate.py release.sqlite /tmp/old /tmp/new
```

`emulate.py` applies each fork SQL file the way world does: `ae16ef07` runs a
file as one multi-statement batch; `bbb9a0b4` runs verify, then one
transaction per file with rows-affected counted as matched rows
(CLIENT_FOUND_ROWS), verify again, and rolls back a coupled file that changed
rows but still verifies with rows. SQLite compares case-sensitively and
without padding, unlike latin1_swedish_ci; the Windows CI runs on MariaDB
12.3.3 gave the same per-file counts.
