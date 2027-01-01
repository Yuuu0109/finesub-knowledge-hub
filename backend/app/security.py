import hashlib
import hmac
import os
import secrets
import time

from fastapi import Depends, HTTPException, Request
from sqlalchemy import and_, or_, select

from .db import (AccessGate, AccessSession, AccountSession, DEFAULT_TEAM_ID, LoginSession,
                 Session, Team, TeamAdmin, TeamMember, User)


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


def resolve_team(db, team_ref: str | None = None):
    key = (team_ref or DEFAULT_TEAM_ID).strip() or DEFAULT_TEAM_ID
    team = db.scalar(select(Team).where((Team.slug == key) | (Team.id == key)))
    if not team or not team.active:
        raise HTTPException(404, '团队不存在或已停用')
    return team


def team_passphrase_hash(db, team: Team) -> str:
    if not team.legacy_access:
        return ''
    if team.id == DEFAULT_TEAM_ID:
        gate = db.get(AccessGate, 1)
        return gate.passphrase_hash if gate else ''
    return team.passphrase_hash or ''


def has_team_grant(db, user: User | None, team_id: str) -> bool:
    """A grant is persistent. An elevated login is checked separately."""
    if not team_id or not user or not user.active or not user.password:
        return False
    if user.is_super_admin and user.role == 'admin':
        return True
    if db.scalar(select(TeamMember.active).where(
            TeamMember.user_id == user.id, TeamMember.team_id == team_id)) is False:
        return False
    return db.scalar(select(TeamAdmin.id).where(
        TeamAdmin.user_id == user.id, TeamAdmin.team_id == team_id)) is not None


def can_manage_team(db, user: User | None, team_id: str) -> bool:
    return getattr(user, '_elevated', True) and has_team_grant(db, user, team_id)


def accessible_user_ids(db, team_id: str, *, managers_only=False) -> set[str]:
    """Current recipients. Old authorship by itself never grants team access."""
    grants = select(TeamAdmin.user_id).where(TeamAdmin.team_id == team_id)
    disabled = select(TeamMember.user_id).where(TeamMember.team_id == team_id, TeamMember.active.is_(False))
    access = and_(User.password != '', or_(
        and_(User.role == 'admin', User.is_super_admin.is_(True)),
        and_(User.id.in_(grants), User.id.not_in(disabled))))
    if not managers_only:
        members = select(TeamMember.user_id).where(TeamMember.team_id == team_id, TeamMember.active.is_(True))
        access = or_(access, User.id.in_(members))
    return set(db.scalars(select(User.id).where(User.active.is_(True), access)))


def account_teams(db, user):
    teams = select(Team).where(Team.active.is_(True))
    if not (user.is_super_admin and user.role == 'admin'):
        members = select(TeamMember.team_id).where(TeamMember.user_id == user.id)
        grants = select(TeamAdmin.team_id).where(TeamAdmin.user_id == user.id)
        teams = teams.where(or_(Team.id.in_(members.where(TeamMember.active.is_(True))),
                                and_(Team.id.in_(grants), Team.id.not_in(members))))
    return list(db.scalars(teams.order_by(Team.created_at, Team.id)))


def access_session(request: Request, db):
    token = request.cookies.get('review_access', '')
    account = db.get(AccountSession, token_hash(token)) if token else None
    if account:
        user = db.get(User, account.user_id) if account.expires > int(time.time()) else None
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
    session = db.get(AccessSession, token_hash(token)) if token else None
    user = db.get(User, session.user_id) if session and session.expires > int(time.time()) else None
    if not user or not user.active or user.password or user.role != 'member':
        raise HTTPException(401, '请输入访问口令进入知识库')
    team_id = session.team_id or DEFAULT_TEAM_ID
    team = db.get(Team, team_id)
    if not team or not team.active:
        raise HTTPException(401, '当前团队已停用，请重新选择团队进入')
    if db.scalar(select(TeamMember.active).where(
            TeamMember.team_id == team.id, TeamMember.user_id == user.id)) is False:
        raise HTTPException(401, '当前团队成员资格已停用')
    request.state.team_id = team.id
    request.state.team = team
    return session, user


def current_team_id(request: Request) -> str:
    team_id = getattr(request.state, 'team_id', None)
    if not team_id:
        raise HTTPException(403, '请先加入或选择团队')
    return team_id


def login_key(access, token):
    if isinstance(access, AccountSession):
        # A remembered account cookie alone cannot restore administrator access.
        return token_hash(f'account:{access.id}:{access.team_id}:{token}')
    return token_hash(token)


def current_identity(request: Request, db=Depends(db_session, scope='function')):
    access, member = access_session(request, db)
    request.state.access = access
    token = request.cookies.get('review_session', '')
    login = db.get(LoginSession, login_key(access, token)) if token else None
    user = None
    if (login and login.expires > int(time.time()) and login.access_id == access.id
            and login.team_id == request.state.team_id):
        user = db.get(User, login.user_id)
    if (not has_team_grant(db, user, request.state.team_id)
            or isinstance(access, AccountSession) and user.id != member.id):
        login, user = access, member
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
            'active': user.active, 'passcode_member': not bool(user.password)}

