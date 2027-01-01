import hashlib
import hmac
import secrets
import time

from fastapi import Depends, HTTPException, Request
from sqlalchemy import and_, or_, select

from .db import AccountSession, LoginSession, Session, Team, TeamAdmin, TeamMember, User


def hash_password(password: str) -> str:
    if len(password) < 10 or len(password) > 256:
        raise HTTPException(422, '密码长度需为 10–256 个字符')
    salt = secrets.token_bytes(16)
    value = hashlib.scrypt(password.encode(), salt=salt, n=16384, r=8, p=1)
    return salt.hex() + ':' + value.hex()


def verify_password(password, stored):
    try:
        salt, expected = stored.split(':')
        value = hashlib.scrypt(password.encode(), salt=bytes.fromhex(salt), n=16384, r=8, p=1)
        return hmac.compare_digest(value.hex(), expected)
    except (ValueError, TypeError):
        return False


def token_hash(value):
    return hashlib.sha256(value.encode()).hexdigest()


def db_session():
    with Session() as db:
        try:
            yield db
            db.commit()
        except BaseException:
            db.rollback()
            raise


def has_team_grant(db, user: User | None, team_id: str) -> bool:
    """A grant is persistent. An elevated login is checked separately."""
    if not team_id or not user or not user.active or not user.password:
        return False
    if user.is_super_admin and user.role == 'admin':
        return True
    membership = db.scalar(select(TeamMember.active).where(
        TeamMember.user_id == user.id, TeamMember.team_id == team_id))
    if membership is False or (membership is None and user.role != 'admin'):
        return False
    return db.scalar(select(TeamAdmin.id).where(
        TeamAdmin.user_id == user.id, TeamAdmin.team_id == team_id)) is not None


def can_manage_team(db, user: User | None, team_id: str) -> bool:
    return getattr(user, '_elevated', True) and has_team_grant(db, user, team_id)


def accessible_user_ids(db, team_id: str, *, managers_only=False) -> set[str]:
    """Current recipients. Old authorship by itself never grants team access."""
    grants = select(TeamAdmin.user_id).where(TeamAdmin.team_id == team_id)
    members = select(TeamMember.user_id).where(TeamMember.team_id == team_id)
    active = User.id.in_(members.where(TeamMember.active.is_(True)))
    access = or_(and_(User.role == 'admin', User.is_super_admin.is_(True)),
                 and_(User.id.in_(grants), or_(active, and_(User.role == 'admin', User.id.not_in(members)))))
    if not managers_only:
        access = or_(access, active)
    return set(db.scalars(select(User.id).where(User.active.is_(True), User.password != '', access)))


def account_teams(db, user):
    if not user.active or not user.password:
        return []
    teams = select(Team).where(Team.active.is_(True))
    if not (user.is_super_admin and user.role == 'admin'):
        members = select(TeamMember.team_id).where(TeamMember.user_id == user.id)
        allowed = Team.id.in_(members.where(TeamMember.active.is_(True)))
        if user.role == 'admin':
            grants = select(TeamAdmin.team_id).where(TeamAdmin.user_id == user.id)
            allowed = or_(allowed, and_(Team.id.in_(grants), Team.id.not_in(members)))
        teams = teams.where(allowed)
    return list(db.scalars(teams.order_by(Team.created_at, Team.id)))


def access_session(request: Request, db):
    token = request.cookies.get('review_access', '')
    account = db.get(AccountSession, token_hash(token)) if token else None
    user = db.get(User, account.user_id) if account and account.expires > int(time.time()) else None
    if not user or not user.active or not user.password:
        raise HTTPException(401, '账号已停用或登录已过期，请重新登录')
    team = db.get(Team, account.team_id) if account.team_id else None
    if team and team.active:
        membership = db.scalar(select(TeamMember.active).where(
            TeamMember.team_id == team.id, TeamMember.user_id == user.id))
        if not membership and not has_team_grant(db, user, team.id):
            team = None
    else:
        team = None
    request.state.team = team
    request.state.team_id = team.id if team else None
    return account, user


def current_team_id(request: Request) -> str:
    team_id = getattr(request.state, 'team_id', None)
    if not team_id:
        raise HTTPException(403, '请先加入或选择团队')
    return team_id


def login_key(access, token):
    # A remembered account cookie alone cannot restore administrator access.
    return token_hash(f'account:{access.id}:{access.team_id}:{token}')


def current_identity(request: Request, db=Depends(db_session, scope='function')):
    access, user = access_session(request, db)
    request.state.access = access
    token = request.cookies.get('review_session', '')
    login = db.get(LoginSession, login_key(access, token)) if token else None
    if not (login and login.expires > int(time.time()) and login.access_id == access.id
            and login.user_id == user.id and login.team_id == request.state.team_id
            and has_team_grant(db, user, request.state.team_id)):
        login = access
    user._elevated = login is not access
    if request.method not in ('GET', 'HEAD', 'OPTIONS'):
        if not hmac.compare_digest(request.headers.get('x-csrf-token', ''), login.csrf):
            raise HTTPException(403, '会话校验失败，请刷新页面重试')
    request.state.login = login
    return user


def current_user(request: Request, user=Depends(current_identity, scope='function')):
    current_team_id(request)
    return user


def admin(request: Request, user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    if not can_manage_team(db, user, current_team_id(request)):
        raise HTTPException(403, '此操作仅限管理员')
    return user


def super_admin(user=Depends(admin, scope='function')):
    if not getattr(user, 'is_super_admin', False):
        raise HTTPException(403, '此操作仅限超级管理员')
    return user


def user_view(user):
    elevated = getattr(user, '_elevated', user.role == 'admin')
    return {'id': user.id, 'username': user.username, 'name': user.name, 'role': 'admin' if elevated else 'member',
            'is_super_admin': elevated and bool(getattr(user, 'is_super_admin', False)),
            'active': user.active}

