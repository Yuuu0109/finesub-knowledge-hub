import argparse
import getpass
import re
import secrets
import time
from pathlib import Path

from sqlalchemy import delete, select

from . import compat
from .db import (AccessGate, AccessSession, Asset, Batch, DATA, DEFAULT_TEAM_ID, Job, Session, Team,
                 TeamAdmin, TeamMember, User, init_db)
from .security import has_team_grant, hash_password
from .services import confirm_batch, workspace_lock
from .worker import run_once


def wait_for_job(job_id, timeout=600):
    """Wait until a claimed job reaches a terminal state; None if it never does."""
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        with Session() as db:
            job = db.get(Job, job_id)
            status = job.status if job else None
        if status in ('done', 'failed'):
            return status
        time.sleep(1)
    return None


def check_first_admin(db, username):
    if db.scalar(select(User.id).where(User.is_super_admin.is_(True))):
        raise SystemExit('已有超级管理员，请使用管理设置')
    if db.scalar(select(User.id).where(User.username == username)):
        raise SystemExit('该账号已存在，请用 --username 指定新的账号名，已有账号不会被覆盖')


def main():
    parser = argparse.ArgumentParser(description='FineSub Knowledge Hub 管理命令')
    sub = parser.add_subparsers(dest='command', required=True)
    create = sub.add_parser('init-admin')
    create.add_argument('--username', default='admin')
    create.add_argument('--name', default='管理员')
    create.add_argument('--generate', action='store_true', help='生成随机密码并写入本地 data/initial-account.txt')
    gate = sub.add_parser('set-passphrase', help='设置或更换旧团队访问口令，并使该团队的口令会话失效')
    gate.add_argument('--team', default=DEFAULT_TEAM_ID, help='团队标识（默认 default）')
    gate.add_argument('--generate', action='store_true', help='生成随机口令，保存至 data/access-passphrase.txt')
    new_team = sub.add_parser('create-team', help='创建新的隔离团队知识库')
    new_team.add_argument('slug', help='团队标识（小写字母/数字/-/_）')
    new_team.add_argument('--name', required=True, help='团队显示名称')
    new_team.add_argument('--profile', default='finesub-0.9.0', choices=list(compat.PROFILES))
    legacy = new_team.add_mutually_exclusive_group()
    legacy.add_argument('--legacy-passphrase', action='store_true', help='兼容旧客户端，交互设置团队访问口令')
    legacy.add_argument('--generate', action='store_true', help='兼容旧客户端，生成口令写入 data/access-passphrase-<slug>.txt')
    grant = sub.add_parser('grant-team-admin', help='授予管理员管理指定团队的权限')
    grant.add_argument('username')
    grant.add_argument('--team', required=True)
    imp = sub.add_parser('import-directory')
    imp.add_argument('directory')
    imp.add_argument('--team', default=DEFAULT_TEAM_ID)
    imp.add_argument('--username', default='admin')
    imp.add_argument('--name', default='现有知识库 · 首次导入')
    args = parser.parse_args()
    init_db()
    if args.command == 'init-admin':
        username = args.username.strip().lower()
        if not username or len(username) > 80:
            raise SystemExit('账号长度需为 1–80 个字符')
        with Session() as db:
            check_first_admin(db, username)
        password = secrets.token_urlsafe(18) if args.generate else getpass.getpass('管理员密码（至少 10 位）: ')
        if len(password) < 10:
            raise SystemExit('管理员密码至少 10 位')
        with Session.begin() as db:
            workspace_lock(db, DEFAULT_TEAM_ID)
            check_first_admin(db, username)
            admin_user = User(username=username, name=args.name, password=hash_password(password),
                              role='admin', is_super_admin=True)
            db.add(admin_user)
            db.flush()
            db.add(TeamAdmin(team_id=DEFAULT_TEAM_ID, user_id=admin_user.id))
            if args.generate:
                DATA.mkdir(parents=True, exist_ok=True)
                credentials = DATA / 'initial-account.txt'
                try:
                    with credentials.open('x', encoding='utf-8') as output:
                        output.write(f'账号: {username}\n密码: {password}\n登录后可在账号设置中修改密码。请妥善保管此文件。\n')
                except FileExistsError:
                    raise SystemExit('已有 initial-account.txt，未覆盖。请去掉 --generate 手动设置密码')
                print(f'初始账号已写入 {credentials}')
        print('超级管理员已创建')
    elif args.command == 'set-passphrase':
        passphrase = secrets.token_urlsafe(18) if args.generate else getpass.getpass('访问口令（至少 10 位）: ')
        if len(passphrase) < 10:
            raise SystemExit('访问口令至少 10 位')
        hashed = hash_password(passphrase)
        with Session.begin() as db:
            team = db.scalar(select(Team).where((Team.slug == args.team) | (Team.id == args.team)))
            if not team:
                raise SystemExit(f'找不到团队：{args.team}')
            team = workspace_lock(db, team.id)
            if not team.legacy_access:
                raise SystemExit('旧团队口令入口已关闭')
            team.passphrase_hash = hashed
            if team.id == DEFAULT_TEAM_ID:
                gate = db.get(AccessGate, 1)
                if gate:
                    gate.passphrase_hash = hashed
                else:
                    db.add(AccessGate(id=1, passphrase_hash=hashed))
            db.execute(delete(AccessSession).where(AccessSession.team_id == team.id))
        if args.generate:
            DATA.mkdir(parents=True, exist_ok=True)
            filename = 'access-passphrase.txt' if args.team == DEFAULT_TEAM_ID else f'access-passphrase-{args.team}.txt'
            credentials = DATA / filename
            credentials.write_text(passphrase + '\n', encoding='utf-8')
            print(f'访问口令已写入 {credentials}')
        print(f'团队 {args.team} 的访问口令已设置，该团队的旧口令会话已失效，审核记录保留')
    elif args.command == 'create-team':
        if not re.fullmatch(r'[a-z0-9][a-z0-9_-]{1,48}', args.slug):
            raise SystemExit('团队标识需为 2–49 位小写字母、数字、连字符或下划线，并以字母或数字开头')
        passphrase = secrets.token_urlsafe(18) if args.generate else ''
        if args.legacy_passphrase:
            passphrase = getpass.getpass('团队访问口令（至少 10 位）: ')
        if args.legacy_passphrase and len(passphrase) < 10:
            raise SystemExit('访问口令至少 10 位')
        with Session.begin() as db:
            if db.scalar(select(Team.id).where(Team.slug == args.slug)):
                raise SystemExit(f'团队标识已存在：{args.slug}')
            team = Team(slug=args.slug, name=args.name, profile=args.profile, legacy_access=bool(passphrase),
                        passphrase_hash=hash_password(passphrase) if passphrase else '', active=True)
            db.add(team)
        if args.generate:
            DATA.mkdir(parents=True, exist_ok=True)
            credentials = DATA / f'access-passphrase-{args.slug}.txt'
            credentials.write_text(passphrase + '\n', encoding='utf-8')
            print(f'访问口令已写入 {credentials}')
        print(f'团队 {args.slug}（{args.name}）已创建')
    elif args.command == 'grant-team-admin':
        with Session.begin() as db:
            user = db.scalar(select(User).where(User.username == args.username.lower(), User.active.is_(True)))
            if not user or not user.password:
                raise SystemExit('找不到有效的管理员账号')
            team = db.scalar(select(Team).where((Team.slug == args.team) | (Team.id == args.team)))
            if not team:
                raise SystemExit(f'找不到团队：{args.team}')
            team = workspace_lock(db, team.id)
            member = db.scalar(select(TeamMember).where(TeamMember.team_id == team.id, TeamMember.user_id == user.id))
            if not team.active or (member and not member.active) or (not member and user.role != 'admin'):
                raise SystemExit('请先加入并启用该团队的成员身份')
            exists = db.scalar(select(TeamAdmin.id).where(TeamAdmin.team_id == team.id, TeamAdmin.user_id == user.id))
            if not exists:
                db.add(TeamAdmin(team_id=team.id, user_id=user.id))
        print(f'已授予 {args.username} 管理团队 {args.team} 的权限')
    elif args.command == 'import-directory':
        root = Path(args.directory).resolve(strict=True)
        files = {p.relative_to(root).as_posix(): p.read_bytes() for p in root.rglob('*.md') if '.git' not in p.parts}
        data = compat.make_zip(files)
        with Session.begin() as db:
            team = db.scalar(select(Team).where((Team.slug == args.team) | (Team.id == args.team)))
            if not team:
                raise SystemExit(f'找不到团队：{args.team}')
            user = db.scalar(select(User).where(User.username == args.username.lower()))
            if not team.active or not has_team_grant(db, user, team.id):
                raise SystemExit('找不到该团队的有效管理员')
            batch = Batch(team_id=team.id, name=args.name, source=f'只读导入：{root.name}', author_id=user.id)
            db.add(batch)
            db.flush()
            batch_id, user_id, team_id = batch.id, user.id, team.id
            db.add(Asset(batch_id=batch.id, filename='knowledge.zip', data=data, digest=compat.digest(data)))
            job = Job(team_id=team.id, kind='import', target_id=batch.id)
            db.add(job)
            db.flush()
            job_id = job.id
        # Run only this import; a queued release from another process must not
        # be consumed by the CLI. run_once returns False when another worker won
        # the claim, which is not a failure: wait for that worker's result.
        run_once(job_id)
        if wait_for_job(job_id) is None:
            raise SystemExit('导入任务由其他后台进程接管，仍未结束；请稍后查看任务状态')
        from .db import ImportItem
        with Session.begin() as db:
            batch = db.get(Batch, batch_id)
            if batch.status != 'preview':
                raise SystemExit('导入失败，请查看后台任务日志')
            items = db.scalars(select(ImportItem).where(ImportItem.batch_id == batch_id)).all()
            errors = [i.error for i in items if i.error]
            if errors:
                raise SystemExit('导入预检存在错误：' + '；'.join(errors))
            ids = [i.id for i in items if i.classification != 'duplicate']
            if ids:
                team = workspace_lock(db, team_id)
                user = db.get(User, user_id)
                if not team.active or not has_team_grant(db, user, team_id):
                    raise SystemExit('团队管理权限已变更，批次尚未确认')
                result = confirm_batch(db, batch_id, ids, user, team_id=team_id)
                print(f'已导入 {result["created"]} 个待审核项，未自动裁决或发布')
            else:
                print('全部为重复内容，没有新增待审项')


if __name__ == '__main__':
    main()
