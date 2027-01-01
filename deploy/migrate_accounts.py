"""PostgreSQL deployment bridge. Run by update-server.sh, never at app startup.

The old image can run preview. Preparation uses the candidate's models and is
backwards-compatible. Only a verified, running new image retires the old gate.
"""
import sys

from app.db import engine


CORE = {
    "users": "id username name password active role is_super_admin",
    "teams": "id slug name profile active serial latest_release",
    "team_admins": "id team_id user_id",
    "login_sessions": "id user_id csrf expires",
    "workspace": "id name profile serial latest_release",
    "jobs": "status",
    "revisions": "team_id author_id",
    "releases": "team_id author_id",
}
PERSONAL = {
    "account_sessions": "id team_id user_id csrf expires",
    "team_members": "id team_id user_id active invite_id",
    "team_invites": "id team_id code_hash hint created_by uses max_uses expires_at revoked_at",
}
RETIRED = {
    "access_gate": "id passphrase_hash",
    "access_sessions": "id user_id team_id csrf expires",
}
BINDING = {"team_id", "access_id"}


def require(ok, reason):
    if not ok:
        raise SystemExit(reason)


def columns(conn):
    result = {}
    for table, column in conn.exec_driver_sql("""
        SELECT c.relname, a.attname
        FROM pg_catalog.pg_attribute a
        JOIN pg_catalog.pg_class c ON c.oid=a.attrelid
        WHERE c.relnamespace='public'::regnamespace AND c.relkind='r'
          AND a.attnum>0 AND NOT a.attisdropped
    """):
        result.setdefault(table, set()).add(column)
    return result


def check_columns(actual, required):
    missing = []
    for table, names in required.items():
        if table not in actual:
            missing.append(table)
        else:
            missing.extend(f"{table}.{name}" for name in sorted(set(names.split()) - actual[table]))
    require(not missing, "数据库结构不完整，缺少 " + ", ".join(missing) + "。请保留原库并核对版本。")


def classify(actual):
    check_columns(actual, CORE)
    personal = set(PERSONAL).intersection(actual)
    binding = BINDING.intersection(actual["login_sessions"])
    if personal or binding:
        check_columns(actual, PERSONAL)
        require(binding == BINDING, "账号登录绑定字段不完整，请检查 login_sessions。")
    gate = set(RETIRED).intersection(actual)
    old_team = {"passphrase_hash", "legacy_access"}.intersection(actual["teams"])
    aliases = {"review_as_id", "review_as_team_id"}.intersection(actual["users"])
    if not (gate or old_team or aliases):
        require(personal, "缺少个人账号表，且没有可识别的旧口令结构。")
        return "current"
    check_columns(actual, RETIRED)
    for table, names in RETIRED.items():
        require(actual[table] == set(names.split()), f"{table} 有未知字段，已停止自动迁移。")
    require("passphrase_hash" in old_team and "review_as_id" in aliases
            and ("legacy_access" in old_team) == ("review_as_team_id" in aliases),
            "旧口令结构不完整，请检查 teams 的口令字段和 users 的历史身份字段。")
    if personal:
        return "mixed"
    require("legacy_access" not in old_team, "已有新团队字段却缺少个人账号表，请核对历史迁移。")
    return "legacy"


def prepare(conn, state, actual):
    from app import share_receipts, structured_push  # register business tables
    from app.db import AccountSession, Base, TeamInvite, TeamMember

    require(not conn.exec_driver_sql(
        "SELECT EXISTS (SELECT 1 FROM jobs WHERE status IN ('queued','processing'))").scalar_one(),
        "仍有后台任务，已取消准备。")
    if state == "legacy":
        Base.metadata.create_all(conn, tables=[
            AccountSession.__table__, TeamInvite.__table__, TeamMember.__table__,
        ])
        conn.exec_driver_sql("""
            ALTER TABLE public.login_sessions
              ADD COLUMN team_id VARCHAR(32), ADD COLUMN access_id VARCHAR(64)
        """)
    # The old ORM supplied both NOT NULL values itself. The new application
    # must be able to create teams during the health check / rollback window.
    conn.exec_driver_sql("ALTER TABLE public.teams ALTER COLUMN passphrase_hash SET DEFAULT ''")
    if "legacy_access" in actual["teams"]:
        conn.exec_driver_sql("ALTER TABLE public.teams ALTER COLUMN legacy_access SET DEFAULT false")
    prepared = columns(conn)
    require(classify(prepared) == "mixed", "准备后的账号结构不正确。")
    check_columns(prepared, {t.name: " ".join(t.columns.keys()) for t in Base.metadata.tables.values()})


def finalize(conn, actual):
    # No data tables, account sessions, grants or invitation codes are rewritten.
    conn.exec_driver_sql("DROP TABLE public.access_sessions, public.access_gate RESTRICT")
    if "legacy_access" in actual["teams"]:
        conn.exec_driver_sql("ALTER TABLE public.teams DROP COLUMN legacy_access RESTRICT")
    conn.exec_driver_sql("ALTER TABLE public.teams DROP COLUMN passphrase_hash RESTRICT")
    if "review_as_team_id" in actual["users"]:
        conn.exec_driver_sql("ALTER TABLE public.users DROP COLUMN review_as_team_id RESTRICT")
    conn.exec_driver_sql("ALTER TABLE public.users DROP COLUMN review_as_id RESTRICT")
    require(classify(columns(conn)) == "current", "旧鉴权结构未完全退出，已取消迁移。")


def main(action, db_id, expected=None):
    require(action in {"preview", "prepare", "finalize"}, "未知操作。")
    require(engine.dialect.name == "postgresql", "此升级程序只适用于 PostgreSQL。")
    with engine.begin() as conn:
        if action == "preview":
            conn.exec_driver_sql("SET TRANSACTION READ ONLY")
        target = conn.exec_driver_sql(
            "SELECT current_database(), system_identifier::text FROM pg_control_system()").one()
        require(tuple(target) == ("finesub_review", db_id), "数据库标识与原部署不一致。")
        conn.exec_driver_sql("SET LOCAL search_path = public")
        conn.exec_driver_sql("SET LOCAL lock_timeout = '5s'")
        if action != "preview":
            conn.exec_driver_sql("""
                LOCK TABLE public.teams, public.users, public.login_sessions
                IN ACCESS EXCLUSIVE MODE
            """)
        actual = columns(conn)
        state = classify(actual)
        if action == "preview":
            print(state)
            return
        if action == "prepare":
            require(state == expected, "预览后数据库结构已变化，请重新预览。")
            if state != "current":
                prepare(conn, state, actual)
        elif state != "current":
            require(state == "mixed", "个人账号结构尚未准备完成。")
            conn.exec_driver_sql("LOCK TABLE public.access_gate, public.access_sessions IN ACCESS EXCLUSIVE MODE")
            actual = columns(conn)
            require(classify(actual) == "mixed", "数据库结构在更新中发生变化。")
            finalize(conn, actual)


if __name__ == "__main__":
    main(*sys.argv[1:])
