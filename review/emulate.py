#!/usr/bin/env python3
"""Replay the fork data fixes the way world does, on a SQLite copy of the
release rows (built by peq_to_sqlite.py).

  old: ae16ef07 ApplyForkDataFixes - each file as one multi-statement batch
       (QueryDatabaseMulti stops at the first error), then its verify.
  new: bbb9a0b4 ApplyForkDataFixes - verify; if rows, one transaction per file,
       statement by statement, rows-affected summed (CLIENT_FOUND_ROWS counts
       matched rows, as SQLite does), verify again; a coupled file that changed
       rows but still verifies with rows is rolled back and the update fails.

    emulate.py <release.sqlite> <old checkout> <new checkout>
"""
import importlib.util
import os
import re
import shutil
import sqlite3
import sys
import tempfile


def load_fixes(root):
    gen = os.path.join(root, "Release-NMS-Server", "utils", "scripts", "generate_fork_data_fixes.py")
    spec = importlib.util.spec_from_file_location("gen_" + str(abs(hash(root))), gen)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    fork = os.path.join(root, "Release-NMS-Server", "utils", "sql", "fork")
    fixes = []
    for name in sorted(f for f in os.listdir(fork) if f.endswith(".sql")):
        text = open(os.path.join(fork, name), encoding="utf-8").read().replace("\r\n", "\n")
        apply_sql, verify = mod.split_fix(text)
        writes = [re.sub(r"(?m)^[ \t]*--.*$", "", x).strip() for x in mod.statements(apply_sql)]
        coupled = any(k in name for k in ("charm_of_lore", "loping_vrald", "utenka_trial"))
        fixes.append((name, apply_sql, writes, verify, coupled))
    return fixes


def old_pass(db, fixes, log):
    for name, apply_sql, _, verify, _ in fixes:
        try:
            db.executescript(apply_sql)
        except sqlite3.Error as e:
            log.append(f"  old  {name}: failed ({e})")
            continue
        rows = db.execute(verify).fetchall()
        log.append(f"  old  {name}: {'in place' if not rows else f'left {len(rows)} row(s)'}")


def new_pass(db, fixes, log):
    """Returns True when world would go on, False when it refuses to start."""
    db.isolation_level = None
    warnings = 0
    for name, _, writes, verify, coupled in fixes:
        try:
            pending = db.execute(verify).fetchall()
        except sqlite3.Error as e:
            log.append(f"  new  {name}: verify failed ({e}) -> FATAL")
            return False
        if not pending:
            log.append(f"  new  {name}: in place")
            continue
        db.execute("BEGIN")
        changed = 0
        for sql in writes:
            try:
                changed += db.execute(sql).rowcount
            except sqlite3.Error as e:
                db.execute("ROLLBACK")
                log.append(f"  new  {name}: statement failed ({e}) -> rolled back, FATAL")
                return False
        rows = db.execute(verify).fetchall()
        if changed and rows and coupled:
            db.execute("ROLLBACK")
            log.append(f"  new  {name}: changed {changed} but {len(rows)} row(s) remain -> rolled back, FATAL")
            return False
        db.execute("COMMIT")
        if not rows:
            log.append(f"  new  {name}: verified, changed {changed}")
        else:
            warnings += 1
            log.append(f"  new  {name}: WARNING changed {changed}, {len(rows)} unresolved: {rows[:3]}")
    log.append(f"  new  checked {len(fixes)} files, exceptions {warnings}")
    return True


def copy(src):
    tmp = tempfile.NamedTemporaryFile(suffix=".sqlite", delete=False)
    tmp.close()
    shutil.copy(src, tmp.name)
    return sqlite3.connect(tmp.name)


def snapshot(db, sql):
    return db.execute(sql).fetchall()


def main():
    base, old_root, new_root = sys.argv[1:4]
    old, new = load_fixes(old_root), load_fixes(new_root)
    tasks = ("SELECT taskid, COUNT(*), SUM(step), SUM(goalcount), MAX(activityid) FROM task_activities "
             "WHERE taskid IN (3666, 302000, 600272, 620015) OR taskid BETWEEN 600260 AND 600271 GROUP BY taskid")

    def scenario(title, prepare=None, old_first=False, runs=1):
        db = copy(base)
        log = [title]
        if old_first:
            old_pass(db, old, log)
        if prepare:
            prepare(db)
            db.commit()
        ok = True
        for i in range(runs):
            if runs > 1:
                log.append(f"  -- start {i + 1}")
            ok = new_pass(db, new, log) and ok
        print("\n".join(log))
        print("  => world", "starts" if ok else "REFUSES TO START")
        print()
        return db

    a = scenario("A. December release rows (a -27 world), branch fixes, then a second start", runs=2)
    b = scenario("B. -28 world: ae16ef07 fixes applied first, then branch fixes, then a second start",
                 old_first=True, runs=2)
    print("A vs B, tasks touched (taskid, rows, sum step, sum goalcount, max activity) identical:",
          snapshot(a, tasks) == snapshot(b, tasks))
    for t in ("task_activities", "data_buckets", "items", "npc_types", "doors", "spawn2"):
        same = snapshot(a, f"SELECT * FROM {t} ORDER BY 1, 2") == snapshot(b, f"SELECT * FROM {t} ORDER BY 1, 2") \
            if t not in ("data_buckets", "spawn2") else \
            snapshot(a, f"SELECT * FROM {t} ORDER BY 2, 3") == snapshot(b, f"SELECT * FROM {t} ORDER BY 2, 3")
        print(f"  {t}: {'same' if same else 'DIFFERENT'}")
    print()

    scenario("C. -28 world with a local edit to Hemfar step 19",
             prepare=lambda db: db.execute("UPDATE task_activities SET description_override='local' "
                                           "WHERE taskid=3666 AND activityid=19"), old_first=True)
    scenario("D. release world with a local edit to Vrald step 20",
             prepare=lambda db: db.execute("UPDATE task_activities SET goalcount=3 WHERE taskid=302000 AND activityid=20"))
    scenario("E. -28 world whose Hemfar flag was given an expiry",
             prepare=lambda db: db.execute("UPDATE data_buckets SET expires=1 WHERE `key`='nms_fork:charm_of_lore_tasks'"),
             old_first=True)
    scenario("F. release world where Utenka's trial already points at zone 394 for step 1 only",
             prepare=lambda db: db.execute("UPDATE task_activities SET zones='394' WHERE taskid=600272 AND activityid=1"))


if __name__ == "__main__":
    main()
