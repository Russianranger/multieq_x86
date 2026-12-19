#!/usr/bin/env python3
"""Load chosen tables of a mysqldump (release-peq.sql) into SQLite.

    peq_to_sqlite.py <dump.sql> <out.sqlite> table[:column=id,id,...] ...

A table given as items:id=1,2,3 keeps only rows whose column is in the list
(the column must be the first column of the table). Column defaults and the
primary key are kept, so INSERTs that omit columns behave as in MariaDB.
"""
import re
import sqlite3
import sys

TOKEN = re.compile(r"'(?:[^'\\]|\\.)*'|NULL|[-+0-9.eE]+")
ESC = {"0": "\0", "n": "\n", "r": "\r", "t": "\t", "Z": "\x1a", "b": "\b"}


def unescape(s):
    out, i = [], 0
    while i < len(s):
        c = s[i]
        if c == "\\" and i + 1 < len(s):
            n = s[i + 1]
            out.append(ESC.get(n, n))
            i += 2
            continue
        out.append(c)
        i += 1
    return "".join(out)


def value(tok):
    if tok == "NULL":
        return None
    if tok.startswith("'"):
        return unescape(tok[1:-1])
    try:
        return int(tok)
    except ValueError:
        return float(tok)


def create_sql(name, lines):
    cols, pk, uniques, auto = [], None, [], None
    for line in lines:
        line = line.strip().rstrip(",")
        m = re.match(r"`(\w+)` (\w+)(\([^)]*\))?(.*)$", line)
        if m:
            col, typ, rest = m[1], m[2].lower(), m[4]
            affinity = "INTEGER" if "int" in typ else "REAL" if typ in ("float", "double", "decimal") else "TEXT"
            d = re.search(r"DEFAULT ('(?:[^'\\]|\\.)*'|NULL|[-+0-9.]+|current_timestamp\(\))", rest)
            default = ""
            if d:
                dv = d[1]
                default = " DEFAULT CURRENT_TIMESTAMP" if dv.startswith("current") else " DEFAULT " + (
                    "'" + unescape(dv[1:-1]).replace("'", "''") + "'" if dv.startswith("'") else dv)
            if "AUTO_INCREMENT" in rest:
                auto = col
            notnull = " NOT NULL" if "NOT NULL" in rest and not d and "AUTO_INCREMENT" not in rest else ""
            cols.append([col, affinity, default + notnull])
            continue
        m = re.match(r"PRIMARY KEY \((.*?)\)", line)
        if m:
            pk = [c.strip("` ") for c in m[1].split(",")]
            continue
        m = re.match(r"UNIQUE KEY `\w+` \((.*?)\)", line)
        if m:
            uniques.append([re.sub(r"\(\d+\)", "", c).strip("` ") for c in m[1].split(",")])
    defs = []
    for col, aff, extra in cols:
        if auto == col and pk == [col]:
            defs.append(f'"{col}" INTEGER PRIMARY KEY AUTOINCREMENT')
        else:
            defs.append(f'"{col}" {aff}{extra}')
    if pk and not (auto and pk == [auto]):
        defs.append("PRIMARY KEY (" + ",".join(f'"{c}"' for c in pk) + ")")
    for u in uniques:
        defs.append("UNIQUE (" + ",".join(f'"{c}"' for c in u) + ")")
    return f'CREATE TABLE "{name}" ({", ".join(defs)})', [c[0] for c in cols]


def main():
    dump, out, specs = sys.argv[1], sys.argv[2], sys.argv[3:]
    want = {}
    for s in specs:
        name, _, filt = s.partition(":")
        keep = None
        if filt:
            col, _, ids = filt.partition("=")
            keep = {int(x) for x in ids.split(",") if x}
        want[name] = keep
    db = sqlite3.connect(out)
    table, create, inserting = None, None, False
    columns, counts = {}, {}
    with open(dump, encoding="latin-1") as fh:   # bytes kept 1:1
        for line in fh:
            if inserting:
                row = [value(t) for t in TOKEN.findall(line.rstrip().rstrip(",;")[1:-1])]
                if len(row) != len(columns[table]):
                    raise SystemExit(f"{table}: {len(row)} values for {len(columns[table])} columns: {line[:200]}")
                keep = want[table]
                if keep is None or row[0] in keep:
                    db.execute(f'INSERT INTO "{table}" VALUES ({",".join("?" * len(row))})', row)
                    counts[table] += 1
                if line.rstrip().endswith(";"):
                    inserting = False
                continue
            if line.startswith("CREATE TABLE `"):
                table = line.split("`")[1]
                create = [] if table in want else None
                continue
            if create is not None:
                if line.startswith(")"):
                    sql, columns[table] = create_sql(table, create)
                    db.execute(sql)
                    counts[table] = 0
                    create = None
                else:
                    create.append(line)
                continue
            if line.startswith("INSERT INTO `"):
                name = line.split("`")[1]
                if name in columns:
                    table, inserting = name, True
                    if not line.rstrip().endswith("VALUES"):
                        raise SystemExit("unexpected INSERT layout: " + line[:120])
    db.execute("CREATE TABLE IF NOT EXISTS DUAL (x INTEGER)")
    db.execute("INSERT INTO DUAL VALUES (1)")
    db.commit()
    print(counts)


if __name__ == "__main__":
    main()
