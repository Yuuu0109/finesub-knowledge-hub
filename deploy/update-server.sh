#!/usr/bin/env bash
# FineSub Knowledge Hub account-only server. Run from the original Compose project directory.
set -Eeuo pipefail
umask 077
export LC_ALL=C
fail() { echo "中止：$*" >&2; exit 1; }
payload=account-update
[[ -f compose.yml && -f .env && -f backend/app/main.py ]] || fail '请在已有的 Compose 部署目录中运行，不要新建项目或改动 .env。'
if docker compose version >/dev/null 2>&1; then
    compose=(docker compose)
else
    docker-compose version >/dev/null || fail '未找到 Docker Compose。'
    compose=(docker-compose)
fi
label() { docker inspect -f "{{index .Config.Labels \"com.docker.compose.$2\"}}" "$1"; }
app=
containers=$(docker ps -q --filter label=com.docker.compose.service=app)
for id in $containers; do
    dir=$(label "$id" project.working_dir)
    [[ "$dir" -ef . ]] || continue
    [[ -z "$app" ]] || fail '同一目录有多个 app 容器。'
    app=$id
done
[[ -n "$app" ]] || fail '此目录没有运行中的 Compose app，请在原目录执行。'
project=$(label "$app" project)
files=$(label "$app" project.config_files)
envfiles=$(label "$app" project.environment_file)
[[ -n "$project" && -n "$files" && "$files" != '<no value>' ]] || fail '无法识别原项目。'
compose+=(-p "$project")
IFS=, read -ra config_files <<< "$files"
for file in "${config_files[@]}"; do
    [[ -f "$file" ]] || fail "缺少原配置 $file"
    compose+=(-f "$file")
done
env_files=()
if [[ -n "$envfiles" && "$envfiles" != '<no value>' ]]; then
    IFS=, read -ra env_files <<< "$envfiles"
    for file in "${env_files[@]}"; do
        [[ -f "$file" ]] || fail "缺少环境文件 $file"
        compose+=(--env-file "$file")
    done
fi
dc() { "${compose[@]}" "$@"; }
sql() { dc exec -T db psql -X -v ON_ERROR_STOP=1 -U review -d finesub_review -Atq "$@"; }
admins() {
    local names
    names=$(sql -c "SELECT username || CASE WHEN active AND role='admin' THEN '（启用）' ELSE '（不可用）' END FROM users u WHERE (to_jsonb(u)->>'is_super_admin')::boolean IS TRUE ORDER BY username")
    if [[ -n "$names" ]]; then printf '本服务器超级管理员账号\n%s\n' "$names"
    else echo '当前没有超级管理员。'; fi
}
echo "原项目 $project，配置 $files"
dc config --quiet
original=$(docker inspect -f '{{.Id}}' "$app")
current=$(dc ps -q app)
[[ -n "$current" && "$(docker inspect -f '{{.Id}}' "$current")" == "$original" ]] || fail '部署配置与 app 不匹配。'
db=$(dc ps -q db)
[[ -n "$db" && "$(docker inspect -f '{{.State.Running}}' "$db")" == true ]] || fail '原数据库未运行。'
db_id=$(sql -c 'SELECT system_identifier FROM pg_control_system()')
[[ "$db_id" =~ ^[0-9]+$ ]] || fail '无法确认原数据库标识。'
check_target() {
    dc exec -T "$1" python - "$db_id" <<'PY'
import sys
from app.db import engine
with engine.connect() as c:
    actual = c.exec_driver_sql('SELECT current_database(),system_identifier::text FROM pg_control_system()').one()
    if tuple(actual) != ('finesub_review', sys.argv[1]):
        raise SystemExit('应用并未使用此项目的 PostgreSQL，已中止')
PY
}
check_target app
[[ $# -le 1 ]] || fail '不支持额外参数。'
mode=${1:---preview}
case "$mode" in
    --admins) admins; exit 0 ;;
    --preview|--update|--reset) ;;
    *) fail '用法：bash update-server.sh [--preview | --update | --admins]' ;;
esac
command -v flock >/dev/null || fail '缺少 flock，无法防止并发升级。'
exec 9<compose.yml
flock -n 9 || fail '其他升级正在运行。'
[[ -f "$payload/SHA256SUMS" && -d backend/app && ! -L backend && ! -L backend/app ]] || fail '请完整解压更新包，并检查后端目录。'
(cd "$payload" && sha256sum -c --quiet SHA256SUMS)
report() {
    local members="(SELECT count(*) FROM team_members)" invites="(SELECT count(*) FROM team_invites)"
    if [[ "$1" == legacy ]]; then members=0; invites=0; fi
    sql -c "SELECT '账号 '|| (SELECT count(*) FROM users) || '，团队 ' || (SELECT count(*) FROM teams) || '，成员关系 ' || $members || '，团队口令 ' || $invites || '，修订 ' || (SELECT count(*) FROM revisions) || '，发布记录 ' || (SELECT count(*) FROM releases)"
}
schema_state() {
    dc exec -T app python - preview "$db_id" < "$payload/migrate_accounts.py"
}
# Use only this package's manifest. Old files left over from an earlier extraction
# must never switch a normal upgrade into a reset.
kind=update
if grep -Eq '^[0-9a-f]{64}  reset_database\.py$' "$payload/SHA256SUMS"; then
    kind=account-only
    [[ "$mode" != --update ]] || fail '这是旧测试环境清理专包，请重新解压常规更新包。'
    [[ -f "$payload/reset_database.py" && ! -L "$payload/reset_database.py" ]] || fail '缺少初始化脚本。'
    echo '请核对以下清理范围。预览不修改数据库。'
    token=$(dc exec -T app python - preview "$db_id" < "$payload/reset_database.py")
    [[ "$token" =~ ^[0-9a-f]{64}$ ]] || fail '无法核对超级管理员和默认团队。'
else
    [[ "$mode" != --reset ]] || fail '本包仅用于保留数据的常规更新，不支持清库。'
    grep -Eq '^[0-9a-f]{64}  migrate_accounts\.py$' "$payload/SHA256SUMS" &&
        [[ -f "$payload/migrate_accounts.py" && ! -L "$payload/migrate_accounts.py" ]] || fail '请重新完整解压本次常规更新包。'
    schema=$(schema_state) || fail '账号结构检查未通过，原服务未停止。'
    case "$schema" in
        current) echo '识别到独立个人账号库。' ;;
        mixed) echo '识别到个人账号与旧共享口令共存的数据库。' ;;
        legacy) echo '识别到旧版团队库，将补齐个人账号表。原库尚无独立成员关系和团队口令记录。' ;;
        *) fail '无法识别数据库版本，已停止。' ;;
    esac
    echo '常规更新：保留账号、昵称、团队、有效团队邀请和业务历史。'
    if [[ "$schema" != current ]]; then
        echo '验证新版服务后将移除旧共享口令与旧访问会话。未绑定个人账号的历史作者保留记录，不能再用旧口令登录。'
        admins
        sql -c "SELECT '无独立密码的历史账号 ' || count(*) FROM users WHERE password=''"
    fi
    report "$schema"
fi
if [[ "$mode" == --preview ]]; then
    echo '仅预览，未更改服务或数据库。'
    exit 0
fi
worker=$(dc ps -q worker)
[[ -n "$worker" && "$(docker inspect -f '{{.State.Running}}' "$worker")" == true ]] || fail '原 worker 未运行。'
check_target worker
for id in "$app" "$worker"; do
    paths=$(docker inspect -f '{{range .Mounts}}{{println .Destination}}{{end}}' "$id")
    if grep -Eq '^(/app|/app/backend(/.*)?|/app/upgrade(/.*)?)$' <<< "$paths"; then fail '检测到自定义 /app 挂载，请人工核对。'; fi
done
old=$(docker inspect -f '{{.Image}}' "$app")
[[ "$old" == "$(docker inspect -f '{{.Image}}' "$worker")" ]] || fail '原 app 和 worker 镜像不同。'
[[ "$(sql -c "SELECT count(*) FROM jobs WHERE status IN ('queued','processing')")" == 0 ]] || fail '有任务在排队或运行，请完成后再升级。'
target=$(docker inspect -f '{{.Config.Image}}' "$app")
[[ -n "$target" && "$target" != *@* && "$target" != sha256:* && "$target" == "$(docker inspect -f '{{.Config.Image}}' "$worker")" ]] || fail '当前部署未使用同一可更新镜像标签。'
dc config --images | grep -Fx -- "$target" >/dev/null || fail '部署文件里的镜像与当前运行的镜像不匹配。'
if [[ "$mode" == --reset ]]; then
    echo '此操作将清空以上云端数据。仅保留超级管理员和默认团队配置。'
    read -r -p '确认后输入大写 RESET 并回车，其他输入取消：' confirmation || fail '未收到确认。'
    [[ "$confirmation" == RESET ]] || fail '已取消。'
fi
mkdir -p data/backups
save=$(mktemp -d "data/backups/before-$kind-$(date +%Y%m%d-%H%M%S)-XXXXXX")
tag="finesub-review:backup-${save##*/}"
echo "升级备份目录 $save，旧镜像 $tag"
docker image tag "$old" "$tag"
printf '%s\n%s\n%s\n' "$old" "$tag" "$target" > "$save/image.txt"
printf '%q ' "${compose[@]}" > "$save/compose-command.txt"
sources=(backend/app backend/requirements.lock Dockerfile)
for f in backend/requirements-native.txt .dockerignore; do
    if [[ -f "$f" ]]; then sources+=("$f"); fi
done
tar -czf "$save/source.tar.gz" "${sources[@]}"
mkdir "$save/config"
cp -p -- .env "$save/config/.env"
i=0
for f in "${config_files[@]}" "${env_files[@]}"; do
    i=$((i+1))
    cp -p -- "$f" "$save/config/$i-${f##*/}"
done
# Only install expected application files. Do not replace Compose, .env, Caddy or engine directories.
while read -r sum path; do
    case "$path" in reset_database.py|migrate_accounts.py|Dockerfile|.dockerignore|backend/requirements.lock|backend/requirements-native.txt|backend/app/*.py|backend/app/*.json) ;; *) fail "异常文件 $path" ;; esac
    [[ "$path" != *..* && ! -L "$path" ]] || fail "不支持该路径 $path"
done < "$payload/SHA256SUMS"
candidate="finesub-review:update-${save##*/}"
echo '复用原镜像中的 Python 和依赖，离线构建新版。原服务仍在运行。'
docker build --pull=false --network=none -t "$candidate" -f - "$payload" <<DOCKERFILE
FROM $tag
WORKDIR /app/upgrade/backend
COPY backend/requirements.lock backend/requirements-native.txt ./
COPY backend/app/*.py backend/app/*.json ./app/
USER review
RUN python -m pip --disable-pip-version-check check
CMD ["python", "-m", "uvicorn", "app.main:app", "--host", "0.0.0.0", "--port", "8765"]
DOCKERFILE
new=$(docker image inspect -f '{{.Id}}' "$candidate")
[[ -n "$new" ]] || fail '没有找到新镜像。'
printf 'services:\n  app:\n    image: "%s"\n' "$candidate" > "$save/check.yml"
expected=$(grep -F '  backend/app/' "$payload/SHA256SUMS" | sed 's#  backend/#  #' | LC_ALL=C sort | sha256sum | cut -d' ' -f1)
probe() {
    dc -f "$save/check.yml" run --rm -T --no-deps app python - "$db_id" "$expected" <<'PY'
import hashlib, os, sys
from pathlib import Path
from importlib import metadata
from app.db import engine
from app.main import app
from app import worker

lines = ['%s  %s\n' % (hashlib.sha256(p.read_bytes()).hexdigest(),p.as_posix())
         for ext in ('*.py','*.json') for p in Path('app').glob(ext)]
if hashlib.sha256(''.join(sorted(lines)).encode()).hexdigest() != sys.argv[2]:
    raise SystemExit('镜像内代码与本次更新不一致')
locks = ['requirements.lock']
if os.environ.get('REVIEW_FS10_SRC') or os.environ.get('REVIEW_FS09_SRC'):
    locks.append('requirements-native.txt')
issues = []
for lock in locks:
    for item in Path(lock).read_text(encoding='utf-8').splitlines():
        item = item.partition('#')[0].strip()
        if not item:
            continue
        package, required = item.split('==')
        try:
            actual = metadata.version(package)
        except metadata.PackageNotFoundError:
            actual = '缺失'
        if required != actual:
            issues.append(f'{item} (现有 {actual})')
if issues:
    raise SystemExit('镜像依赖不匹配，未停服：' + ', '.join(issues))
print('运行镜像依赖版本已核对。')

spec = app.openapi()
paths = set(spec['paths'])
if '/api/auth/sign-in' not in paths or any(path.endswith(('/auth/enter','/auth/upgrade','/passphrase','/legacy-access')) for path in paths):
    raise SystemExit('账号接口版本不符')
registration = spec['paths']['/api/auth/register']['post']['requestBody']['content']['application/json']['schema']
fields = spec['components']['schemas'][registration['$ref'].rsplit('/', 1)[-1]]
if set(fields['required']) != {'username','password','invite'} or set(fields['properties']) != set(fields['required']):
    raise SystemExit('未检测到三项必填注册接口，未停服')
with engine.connect() as c:
    c.exec_driver_sql('SET TRANSACTION READ ONLY')
    actual = c.exec_driver_sql('SELECT current_database(),system_identifier::text FROM pg_control_system()').one()
    if tuple(actual) != ('finesub_review', sys.argv[1]):
        raise SystemExit('新配置指向了其他数据库')
PY
}
probe
run_database() {
    dc -f "$save/check.yml" run --rm -T --no-deps app python - "$1" "$db_id" "$token" < "$payload/reset_database.py"
}
# Only roll back the application while the old schema is still usable.
restore_service() {
    (cd "$save" && sha256sum -c --quiet SHA256SUMS) || return 1
    tar -xzf "$save/source.tar.gz" || return 1
    docker image tag "$old" "$target" || return 1
    dc up -d --no-build --no-deps --force-recreate app || return 1
    dc up -d --no-build --no-deps --force-recreate worker || return 1
}
phase=before
on_exit() {
    local rc=$?
    trap - EXIT
    if [[ $rc -ne 0 ]]; then
        echo "更新未完成，备份目录 $save，旧镜像 $tag。" >&2
        if [[ $phase == stopped ]]; then
            echo '尚未切换服务，尝试启动原容器。' >&2
            dc start app worker || echo '请检查原容器日志。' >&2
        elif [[ $phase == updating ]]; then
            echo '常规升级未完成，尝试恢复旧源码和镜像，保留原数据库。' >&2
            restore_service || echo '自动恢复失败，请根据备份目录核对原镜像、配置和容器日志。' >&2
        elif [[ $phase == finalizing ]]; then
            echo '新版服务已通过检查，收尾操作未确认完成。保留新版服务和备份，请重新预览后重试常规更新，勿启动旧镜像。' >&2
        elif [[ $phase == migrating ]]; then
            if [[ "$(sql -c "SELECT to_regclass('public.access_gate') IS NOT NULL AND to_regclass('public.access_sessions') IS NOT NULL")" == t ]]; then
                echo '初始化未提交，旧结构仍在，尝试恢复原容器。' >&2
                dc start app worker || echo '请检查原容器日志。' >&2
            else
                echo '初始化已提交或数据库状态无法确认。请保留数据库、镜像和备份，检查错误，切勿清卷、重复清库或启动旧镜像。' >&2
            fi
        elif [[ $phase == initialized ]]; then
            echo "已提交初始化。切勿重复清库。新版镜像 $candidate，目标标签 $target，请检查错误。" >&2
        fi
    fi
    exit "$rc"
}
trap on_exit EXIT
echo '准备停写并备份原数据库。'
phase=stopped
dc stop -t 60 app
for n in {1..60}; do
    pending=$(sql -c "SELECT count(*) FROM jobs WHERE status IN ('queued','processing')")
    [[ "$pending" == 0 ]] && break
    sleep 2
done
[[ "$pending" == 0 ]] || fail '后台任务尚未完成，请稍后重试。'
dc stop -t 60 worker
[[ "$(docker inspect -f '{{.State.Running}}' "$app")" == false && "$(docker inspect -f '{{.State.Running}}' "$worker")" == false ]] || fail '服务未完全停止。'
dc exec -T db pg_dump -U review -d finesub_review -Fc > "$save/database.dump"
[[ -s "$save/database.dump" ]] || fail '备份为空。'
dc exec -T db pg_restore -l < "$save/database.dump" > "$save/database.list"
dc exec -T db pg_restore --file=/dev/null < "$save/database.dump"
(cd "$save" && sha256sum database.dump source.tar.gz > SHA256SUMS)
(cd "$save" && sha256sum -c --quiet SHA256SUMS)
echo "数据库备份已校验：$save/database.dump"
(cd "$payload" && sha256sum -c --quiet SHA256SUMS)
if [[ "$mode" == --reset ]]; then
    phase=migrating
    run_database reset
    phase=initialized
    run_database verify
    echo '超级管理员原账号、默认团队和清理结果已核对。'
else
    report "$schema" > "$save/before.txt"
    if [[ "$schema" != current ]]; then
        echo '准备个人账号结构，保留原有授权、账号与业务数据。'
        dc -f "$save/check.yml" run --rm -T --no-deps app python - prepare "$db_id" "$schema" < "$payload/migrate_accounts.py"
    fi
    phase=updating
fi
while read -r sum path; do
    [[ "$path" != reset_database.py && "$path" != migrate_accounts.py ]] || continue
    install -m 0644 -- "$payload/$path" "$path"
done < "$payload/SHA256SUMS"
grep -Ev '  (reset_database|migrate_accounts)\.py$' "$payload/SHA256SUMS" | sha256sum -c --quiet -
docker image tag "$new" "$target"
dc up -d --no-build --no-deps --force-recreate app
api=$(dc ps -q app)
[[ -n "$api" && "$(docker inspect -f '{{.Image}}' "$api")" == "$new" ]] || fail '应用镜像不符。'
for n in {1..60}; do
    state=$(docker inspect -f '{{.State.Health.Status}}' "$api")
    [[ "$state" == healthy ]] && break
    sleep 2
done
[[ "$state" == healthy ]] || fail 'API 未通过健康检查。'
dc exec -T app python - <<'PY'
import json, http.client
c = http.client.HTTPConnection('127.0.0.1',8765,timeout=10)
for path,field,expected in [('/api/health','status','ok'),('/api/bootstrap','account_auth',True)]:
    c.request('GET',path)
    r=c.getresponse()
    if r.status!=200 or json.loads(r.read()).get(field)!=expected:
        raise SystemExit('服务验证失败 '+path)
c.request('GET','/openapi.json')
spec = json.loads(c.getresponse().read())
routes = spec['paths']
if '/api/auth/sign-in' not in routes or any(k.endswith(('/auth/enter','/auth/upgrade','/passphrase','/legacy-access')) for k in routes):
    raise SystemExit('服务仍存在旧接口')
registration = routes['/api/auth/register']['post']['requestBody']['content']['application/json']['schema']
fields = spec['components']['schemas'][registration['$ref'].rsplit('/', 1)[-1]]
if set(fields['required']) != {'username','password','invite'}:
    raise SystemExit('注册接口版本不符')
c.close()
PY
dc up -d --no-build --no-deps --force-recreate worker
sleep 3
worker=$(dc ps -q worker)
[[ -n "$worker" && "$(docker inspect -f '{{.State.Running}}' "$worker")" == true && "$(docker inspect -f '{{.Image}}' "$worker")" == "$new" ]] || fail 'worker 未运行或镜像不符。'
check_target worker
[[ "$(dc ps -q db)" == "$db" ]] || fail '数据库容器发生变化。'
dc ps app worker
if [[ "$mode" == --reset ]]; then
    sql -c "SELECT '用户 '|| (SELECT count(*) FROM users) || '，团队 ' || (SELECT count(*) FROM teams) || '，修订 ' || (SELECT count(*) FROM revisions) || '，发布记录 ' || (SELECT count(*) FROM releases)"
    admins
    echo "服务端初始化成功。请使用原超级管理员用户名和密码重新登录，新成员使用团队口令加入团队。"
else
    if [[ "$schema" != current ]]; then
        (cd "$payload" && sha256sum -c --quiet SHA256SUMS)
        phase=finalizing
        dc exec -T app python - finalize "$db_id" < "$payload/migrate_accounts.py"
        [[ "$(schema_state)" == current ]] || fail '未能确认已切换至独立账号结构。'
        echo '旧鉴权结构已移除，个人账号迁移完成。'
    fi
    report current > "$save/after.txt"
    echo '升级前后数据概况'
    cat "$save/before.txt" "$save/after.txt"
    if ! cmp -s "$save/before.txt" "$save/after.txt"; then
        echo '记录数量有变化，请核对服务恢复后是否已有新操作。' >&2
    fi
    echo '服务端更新成功。新用户注册必须提供团队口令，已有账号仍可直接登录。'
fi
phase=done
echo "备份 $save，请安全保留并另存到受控位置。"
