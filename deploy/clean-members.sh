#!/usr/bin/env bash
# One-off maintenance for the account-only FineSub Knowledge Hub deployment.
# Use the running project's containers, including any local image/Compose overrides.
set -Eeuo pipefail
umask 077

fail() { echo "中止：$*" >&2; exit 1; }
mode=${1:---preview}
[[ $# -le 1 && ( "$mode" == --preview || "$mode" == --apply ) ]] ||
    fail '用法：bash clean-members.sh [--preview | --apply]'
[[ -f compose.yml && -f .env ]] || fail '请进入原部署目录再执行。'
exec 9<compose.yml
flock -n 9 || fail '升级或清理正在进行，请稍后再试。'

label() { docker inspect -f "{{index .Config.Labels \"com.docker.compose.$2\"}}" "$1"; }
container() {
    local ids id dir found=''
    ids=$(docker ps -q --filter "label=com.docker.compose.service=$1") || return 1
    for id in $ids; do
        dir=$(label "$id" project.working_dir) || return 1
        [[ "$dir" -ef . ]] || continue
        [[ -z "$found" ]] || fail "当前目录存在多个运行中的 $1 容器。"
        found=$id
    done
    [[ -n "$found" ]] || fail "在此目录未找到运行中的 $1 容器。"
    echo "$found"
}
app=$(container app)
worker=$(container worker)
db=$(container db)
project=$(label "$app" project)
[[ -n "$project" && "$project" != '<no value>' && "$(label "$db" project)" == "$project" &&
   "$(label "$worker" project)" == "$project" ]] || fail '容器不属于同一 Compose 项目。'
sql() { docker exec "$db" psql -X -v ON_ERROR_STOP=1 -U review -d finesub_review -Atq -c "$1"; }
db_id=$(sql 'SELECT system_identifier FROM pg_control_system()')
[[ "$db_id" =~ ^[0-9]+$ ]] || fail '无法核对数据库标识。'
echo "项目 $project，数据库 finesub_review，范围为所有团队。"

python_code() {
cat <<'PY'
import hashlib
import json
import sys

from sqlalchemy import text
from app.db import engine

AUTHORS = """revisions batches reviews material_previews quick_votes decisions
             releases merge_sessions structured_pushes""".split()
REMOVE = ("account_sessions", "login_sessions", "team_members")
KEEP = """teams workspace team_admins team_invites entries assets import_items
          jobs notices audit merge_sources merge_source_docs merge_units share_corpora""".split() + AUTHORS
TABLES = sorted(KEEP + list(REMOVE) + ["users"])
OLD = "请先用修正版常规升级包执行预览和 --update，完成个人账号迁移。请勿清库。"


def require(ok, message):
    if not ok:
        raise SystemExit("中止：" + message)


def check_schema(c):
    columns = {}
    for table, column in c.exec_driver_sql("""
        SELECT t.relname, a.attname FROM pg_class t JOIN pg_attribute a ON a.attrelid=t.oid
        WHERE t.relnamespace='public'::regnamespace AND t.relkind IN ('r','p')
          AND a.attnum>0 AND NOT a.attisdropped
    """):
        columns.setdefault(table, set()).add(column)
    require(not ({"access_gate", "access_sessions"} & columns.keys()
                 or {"passphrase_hash", "legacy_access"} & columns.get("teams", set())
                 or {"review_as_id", "review_as_team_id"} & columns.get("users", set()))
            and {"account_sessions", "team_members", "team_invites"} <= columns.keys()
            and "is_super_admin" in columns.get("users", set())
            and {"team_id", "access_id"} <= columns.get("login_sessions", set()), OLD)
    require(set(TABLES) == columns.keys(), "业务表与此版本不符，请核对服务版本。")
    # Refuse unexpected side effects, including cascading FKs from other schemas.
    require(not c.exec_driver_sql("""
        SELECT EXISTS (
            SELECT 1 FROM pg_constraint
            WHERE contype='f' AND confrelid IN ('users'::regclass, 'team_members'::regclass,
                      'account_sessions'::regclass, 'login_sessions'::regclass, 'entries'::regclass)
              AND (confdeltype NOT IN ('a','r') OR confupdtype NOT IN ('a','r'))
        ) OR EXISTS (
            SELECT 1 FROM pg_trigger WHERE NOT tgisinternal AND tgrelid IN
              ('users'::regclass, 'team_members'::regclass, 'account_sessions'::regclass,
               'login_sessions'::regclass, 'entries'::regclass)
        )
    """).scalar_one(), "发现额外的级联操作或触发器，请先核查。")


def plan(c):
    require(not c.exec_driver_sql("""
        SELECT EXISTS (SELECT 1 FROM jobs WHERE status IN ('queued','processing'))
    """).scalar_one(), "请等待后台导入及发布任务完成。")
    refs = ["SELECT author_id FROM " + table for table in AUTHORS]
    refs.extend(["SELECT actor_id FROM audit", "SELECT created_by FROM team_invites",
                 "SELECT user_id FROM notices"])
    rows = c.exec_driver_sql(f"""
        WITH history AS ({" UNION ".join(refs)})
        SELECT id, username, name, role, is_super_admin, active, password <> '' AS has_password,
               EXISTS (SELECT 1 FROM team_admins a WHERE a.user_id=u.id) AS granted,
               EXISTS (SELECT 1 FROM history h WHERE h.author_id=u.id) AS referenced
        FROM users u ORDER BY id
    """).mappings()
    groups = {"保护": [], "注销并保留历史身份": [], "直接删除": [], "已归档": []}
    for u in rows:
        if u.is_super_admin or u.role == "admin" or u.granted:
            group = "保护"
        elif u.role != "member" or u.is_super_admin is not False:
            raise SystemExit("中止：存在未知账号角色或缺失超管标记。")
        elif not u.active and not u.has_password and u.username == "~archived~" + u.id:
            group = "已归档"
        else:
            group = "注销并保留历史身份" if u.referenced else "直接删除"
        groups[group].append(dict(u))
    require(any(u["is_super_admin"] and u["role"] == "admin" and u["active"] and u["has_password"]
                for u in groups["保护"]), "未找到已启用且有密码的超级管理员。")
    return groups


def show(groups):
    for label, rows in groups.items():
        print(f"{label} {len(rows)} 人", file=sys.stderr)
        if label == "已归档":
            continue
        for u in rows:
            name = json.dumps([u["username"], u["name"]], ensure_ascii=False)
            role = ("超级管理员" if u["is_super_admin"] else "管理员" if u["role"] == "admin"
                    else "团队管理员" if u["granted"] else "普通成员")
            print(f"  {name}  {role}", file=sys.stderr)


def snapshot(c):
    counts = {t: c.exec_driver_sql(f"SELECT count(*) FROM {t}").scalar_one() for t in KEEP}
    fixed = [c.exec_driver_sql(f"SELECT * FROM {t} ORDER BY id").all()
             for t in ("teams", "team_invites", "team_admins")]
    return counts, fixed


def clean(c, groups, archive, delete):
    before = snapshot(c)
    ids = archive + delete
    for table in REMOVE:
        c.execute(text(f"DELETE FROM {table} WHERE user_id=ANY(:ids)"), {"ids": ids})
    c.execute(text("UPDATE entries SET assignee_id=NULL WHERE assignee_id=ANY(:ids)"), {"ids": ids})
    if archive:
        c.execute(text("""
            UPDATE users SET active=false, password='', username='~archived~'||id
            WHERE id=ANY(:ids)
        """), {"ids": archive})
    if delete:
        c.execute(text("DELETE FROM users WHERE id=ANY(:ids)"), {"ids": delete})
    after = plan(c)
    require(after["保护"] == groups["保护"] and not after["直接删除"] and not after["注销并保留历史身份"]
            and {u["id"] for u in after["已归档"]} == {u["id"] for u in groups["已归档"]} | set(archive),
            "管理员或普通账号复核失败，已取消。")
    for table, key in [(t, "user_id") for t in REMOVE] + [("entries", "assignee_id")]:
        require(not c.execute(text(f"SELECT 1 FROM {table} WHERE {key}=ANY(:ids) LIMIT 1"),
                              {"ids": ids}).first(), "仍有会话、成员关系或任务指派，已取消。")
    require(snapshot(c) == before, "团队、授权、口令或历史记录复核失败，已取消。")


def main(mode, db_id, expected=None):
    require(mode in ("preview", "apply") and engine.dialect.name == "postgresql", "操作或数据库不匹配。")
    with engine.begin() as c:
        if mode == "preview":
            c.exec_driver_sql("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY")
        c.exec_driver_sql("SET LOCAL search_path = pg_catalog, public")
        c.exec_driver_sql("SET LOCAL lock_timeout = '5s'")
        target = c.exec_driver_sql("SELECT current_database(),system_identifier::text FROM pg_control_system()").one()
        require(tuple(target) == ("finesub_review", db_id), "应用与备份数据库不一致。")
        check_schema(c)
        if mode == "apply":
            c.exec_driver_sql("LOCK TABLE " + ", ".join(TABLES) + " IN SHARE ROW EXCLUSIVE MODE")
            check_schema(c)
        groups = plan(c)
        archive = [u["id"] for u in groups["注销并保留历史身份"]]
        delete = [u["id"] for u in groups["直接删除"]]
        count = len(archive) + len(delete)
        digest = hashlib.sha256(json.dumps([db_id, groups], sort_keys=True).encode()).hexdigest()
        token = f"{count}:{digest}"
        if mode == "preview":
            show(groups)
            print(token)
            return
        require(expected == token, "预览后名单或历史关联变化，请重新预览。")
        if count:
            clean(c, groups, archive, delete)
    print(f"事务已提交。普通账号已清理 {count} 人，直接删除 {len(delete)} 人，保留历史身份 {len(archive)} 人。")


main(*sys.argv[1:])
PY
}

# The preview token binds the interactive confirmation to this exact roster.
token=$(python_code | docker exec -i "$app" python - preview "$db_id")
[[ "$token" =~ ^([0-9]+):[0-9a-f]{64}$ ]] || fail '预览结果异常。'
count=${BASH_REMATCH[1]}
echo "待清理普通账号共 $count 人。"
if [[ "$mode" == --preview || "$count" == 0 ]]; then
    echo '只读预览完成，未修改数据。'
    exit 0
fi
# Starting the API runs init_db(), which archives orphaned legacy grants.
# Do not restart if that might affect any administrator.
safe=$(sql "SELECT NOT EXISTS (
    SELECT FROM public.team_admins a JOIN public.users u ON a.user_id=u.id
    WHERE u.role <> 'admin' AND NOT EXISTS (
        SELECT FROM public.team_members m WHERE m.team_id=a.team_id AND m.user_id=a.user_id
    )) AND EXISTS (SELECT FROM public.teams WHERE id='default')
       AND EXISTS (SELECT FROM public.workspace WHERE id=1)")
[[ "$safe" == t ]] || fail '存在孤立管理授权或缺少默认工作区，请先核对。'
echo '请核对以上名单。将暂停 API、备份数据库、注销普通账号、清除其会话、成员关系和任务指派。'
read -r -p "确认请输入 DELETE $count 并回车，其他输入取消：" answer || fail '未收到确认。'
[[ "$answer" == "DELETE $count" ]] || fail '已取消，未改动数据。'

mkdir -p data/backups
save=$(mktemp -d "data/backups/before-clean-members-$(date +%Y%m%d-%H%M%S)-XXXXXX")
echo "本次备份目录 $save"
resume() {
    local rc=$? attempt
    trap - EXIT
    trap '' INT TERM HUP
    if ! docker start "$app" >/dev/null; then
        echo "恢复 API 失败，请检查 docker start $app 和容器日志。" >&2
        exit 1
    fi
    for attempt in {1..45}; do
        if [[ "$(docker inspect -f '{{.State.Health.Status}}' "$app")" == healthy ]]; then
            echo '原 API 容器已恢复，健康检查通过。'
            exit "$rc"
        fi
        sleep 2
    done
    echo "尚未确认 API 健康状态，请检查 docker logs $app，先核实清理结果再操作。" >&2
    exit 1
}
trap resume EXIT
trap 'exit 130' INT TERM HUP
docker stop -t 30 "$app" >/dev/null
[[ "$(docker inspect -f '{{.State.Running}}' "$app")" == false ]] || fail 'API 未停止。'
docker exec "$db" pg_dump -U review -d finesub_review -Fc > "$save/database.dump"
[[ -s "$save/database.dump" ]] || fail '备份为空。'
docker exec -i "$db" pg_restore --list < "$save/database.dump" > "$save/contents.txt"
docker exec -i "$db" pg_restore --file=/dev/null < "$save/database.dump"
(cd "$save" && sha256sum database.dump > SHA256SUMS && sha256sum -c SHA256SUMS)
echo '数据库备份已通过可读性检查，正在重新核对名单。'
# The idle worker carries the same application and dependencies. No new image
# or container is needed. The transaction checks the DB identity and locks jobs.
python_code | docker exec -i "$worker" python - apply "$db_id" "$token"
