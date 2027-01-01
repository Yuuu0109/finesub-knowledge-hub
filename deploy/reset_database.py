"""One-time transition from the account + shared access schema on PostgreSQL.

Passed on stdin to the app image by update-server.sh. Never called by startup.
"""
import hashlib
import json
import sys

from sqlalchemy import inspect, text

from app.db import engine


PRESERVED = {"users", "teams", "workspace"}
OBSOLETE = {"access_gate", "access_sessions"}
EMPTY = set("""
    account_sessions login_sessions team_members team_invites team_admins
    entries revisions batches assets import_items reviews material_previews
    quick_votes decisions releases jobs notices audit merge_sessions merge_sources
    merge_source_docs merge_units share_corpora structured_pushes
""".split())
EXPECTED = PRESERVED | EMPTY
OLD_COLUMNS = {
    "users": {"review_as_id", "review_as_team_id"},
    "teams": {"legacy_access", "passphrase_hash"},
}


def require(ok, message):
    if not ok:
        raise SystemExit(message)


def identify(conn, db_id):
    actual = conn.exec_driver_sql(
        "SELECT current_database(),system_identifier::text FROM pg_control_system()").one()
    require(tuple(actual) == ("finesub_review", db_id), "数据库与原部署不一致")
    conn.exec_driver_sql("SET LOCAL search_path = public")


def schema(conn, *, old):
    inspector = inspect(conn)
    tables = set(inspector.get_table_names(schema="public"))
    if old and tables == EXPECTED:
        raise SystemExit("数据库已使用新版结构，禁止重复清空。")
    expected = EXPECTED | OBSOLETE if old else EXPECTED
    require(tables == expected, "数据库结构与本包不一致，差异表 " + ", ".join(sorted(tables ^ expected)))
    for table, names in OLD_COLUMNS.items():
        columns = {c["name"] for c in inspector.get_columns(table, schema="public")}
        require(columns & names == (names if old else set()), f"{table} 的字段与预期不符")


def retained(conn):
    owners = conn.exec_driver_sql(
        "SELECT id,username,name,password,role,active,created_at FROM users WHERE is_super_admin").mappings().all()
    require(len(owners) == 1, "需要且仅允许一个超级管理员，请先核对原账号。")
    owner = owners[0]
    require(owner["active"] and owner["password"] and owner["role"] == "admin",
            "超级管理员未启用或缺少密码，拒绝初始化。")
    team = conn.exec_driver_sql(
        "SELECT id,slug,name,profile,active,created_at FROM teams WHERE id='default'").mappings().one_or_none()
    require(team and team["active"] and team["slug"] == "default", "找不到已启用的默认团队。")
    return owner, team


def fingerprint(owner, team):
    # Compare the preserved fields without printing credentials or writing them to a temporary file.
    return hashlib.sha256(json.dumps([dict(owner), dict(team)], sort_keys=True).encode()).hexdigest()


def inventory(conn):
    return {name: conn.exec_driver_sql(f'SELECT count(*) FROM public."{name}"').scalar_one()
            for name in sorted(EXPECTED)}


def verify(conn, token):
    schema(conn, old=False)
    owner, team = retained(conn)
    require(fingerprint(owner, team) == token, "原超级管理员或默认团队信息不一致。")
    counts = inventory(conn)
    for table, count in counts.items():
        expected = 1 if table in PRESERVED or table == "team_admins" else 0
        require(count == expected, f"{table} 条数异常，预期 {expected}，实际 {count}")
    grant = conn.exec_driver_sql("SELECT team_id,user_id FROM team_admins").one()
    require(tuple(grant) == ("default", owner["id"]), "默认团队管理员授权不正确。")
    for table in ("teams", "workspace"):
        row = conn.exec_driver_sql(f"SELECT name,profile,serial,latest_release FROM {table}").one()
        require(tuple(row) == (team["name"], team["profile"], 0, None), "默认团队发布指针未归零。")


def reset(conn, token):
    from app.db import Base, TeamAdmin
    from app import share_receipts, structured_push  # register additional mapped tables

    require(set(Base.metadata.tables) == EXPECTED, "程序表清单与初始化清单不一致。")
    conn.exec_driver_sql("SET LOCAL lock_timeout = '5s'")
    schema(conn, old=True)
    tables = ", ".join(f'ONLY public."{name}"' for name in sorted(EXPECTED | OBSOLETE))
    conn.exec_driver_sql(f"LOCK TABLE {tables} IN ACCESS EXCLUSIVE MODE")
    schema(conn, old=True)
    owner, team = retained(conn)
    require(token == fingerprint(owner, team), "备份期间超级管理员或默认团队已变化，取消初始化。")
    require(not conn.exec_driver_sql(
        "SELECT EXISTS (SELECT 1 FROM jobs WHERE status IN ('queued','processing'))").scalar_one(),
        "后台任务未处理完。")
    # Explicit list, RESTRICT, no cascading into unrelated tables. DDL is transactional on PostgreSQL.
    clean = ", ".join(f'ONLY public."{name}"' for name in sorted(EMPTY))
    conn.exec_driver_sql(f"TRUNCATE TABLE {clean} RESTRICT")
    conn.exec_driver_sql("DROP TABLE public.access_sessions, public.access_gate RESTRICT")
    conn.exec_driver_sql("ALTER TABLE users DROP COLUMN review_as_id, DROP COLUMN review_as_team_id")
    conn.exec_driver_sql("ALTER TABLE teams DROP COLUMN legacy_access, DROP COLUMN passphrase_hash")
    conn.execute(text("DELETE FROM users WHERE id <> :owner"), {"owner": owner["id"]})
    conn.exec_driver_sql("DELETE FROM teams WHERE id <> 'default'")
    conn.exec_driver_sql("UPDATE teams SET serial=0, latest_release=NULL WHERE id='default'")
    conn.exec_driver_sql("DELETE FROM workspace WHERE id <> 1")
    conn.exec_driver_sql("""
        INSERT INTO workspace (id,name,profile,serial,latest_release)
        SELECT 1,name,profile,0,NULL FROM teams WHERE id='default'
        ON CONFLICT (id) DO UPDATE SET name=EXCLUDED.name, profile=EXCLUDED.profile,
                                      serial=0, latest_release=NULL
    """)
    conn.execute(TeamAdmin.__table__.insert().values(team_id="default", user_id=owner["id"]))
    verify(conn, token)


def main(mode, db_id, token=""):
    require(engine.dialect.name == "postgresql", "只支持原部署的 PostgreSQL。")
    require(mode in {"preview", "reset", "verify"}, "未知的初始化操作。")
    with engine.begin() as conn:
        if mode != "reset":
            conn.exec_driver_sql("SET TRANSACTION READ ONLY")
        identify(conn, db_id)
        if mode == "preview":
            schema(conn, old=True)
            owner, team = retained(conn)
            counts = inventory(conn)
            print(f"保留超级管理员 {owner['username']}，默认团队 {team['name']}。", file=sys.stderr)
            print(f"清理其余 {counts['users'] - 1} 个账号、{counts['teams'] - 1} 个团队、"
                  f"{counts['team_invites']} 个团队口令。", file=sys.stderr)
            print(f"清空全部团队知识库，含 {counts['entries']} 个词条、{counts['revisions']} 条修订、"
                  f"{counts['releases']} 次发布，以及所有投稿、汇总、审核、操作记录和登录会话。", file=sys.stderr)
            print(fingerprint(owner, team))
        elif mode == "reset":
            reset(conn, token)
        else:
            verify(conn, token)


if __name__ == "__main__":
    main(*sys.argv[1:])
