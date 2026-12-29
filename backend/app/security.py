import hashlib
import hmac
import os
import secrets
import time

from fastapi import Depends, HTTPException, Request
from sqlalchemy import select

from .db import AccessGate, AccessSession, DEFAULT_TEAM_ID, LoginSession, Session, Team, TeamAdmin, User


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
    if team.id == DEFAULT_TEAM_ID:
        gate = db.get(AccessGate, 1)
        return gate.passphrase_hash if gate else ''
    return team.passphrase_hash or ''


def can_manage_team(db, user: User | None, team_id: str) -> bool:
    if not user or not user.active or user.role != 'admin' or not user.password:
        return False
    if getattr(user, 'is_super_admin', False):
        return True
    assigned = db.scalars(select(TeamAdmin.team_id).where(TeamAdmin.user_id == user.id)).all()
    if team_id in assigned:
        return True
    # Backward compatibility: legacy single-team admin rows without explicit TeamAdmin grants
    # keep admin access to the default team only, never to newly created isolated teams.
    return team_id == DEFAULT_TEAM_ID and not assigned


def access_session(request: Request, db):
    token = request.cookies.get('review_access', '')
    session = db.get(AccessSession, token_hash(token)) if token else None
    user = db.get(User, session.user_id) if session and session.expires > int(time.time()) else None
    if not user or not user.active or user.password or user.role != 'member':
        raise HTTPException(401, '请输入访问口令进入知识库')
    team_id = session.team_id or DEFAULT_TEAM_ID
    team = db.get(Team, team_id)
    if not team or not team.active:
        raise HTTPException(401, '当前团队已停用，请重新选择团队进入')
    request.state.team_id = team.id
    request.state.team = team
    return session, user


def current_team_id(request: Request) -> str:
    return getattr(request.state, 'team_id', DEFAULT_TEAM_ID)


def current_user(request: Request, db=Depends(db_session, scope='function')):
    access, member = access_session(request, db)
    token = request.cookies.get('review_session', '')
    login = db.get(LoginSession, token_hash(token)) if token else None
    user = db.get(User, login.user_id) if login and login.expires > int(time.time()) else None
    if not can_manage_team(db, user, access.team_id or DEFAULT_TEAM_ID):
        login, user = access, member
    if request.method not in ('GET', 'HEAD', 'OPTIONS'):
        if not hmac.compare_digest(request.headers.get('x-csrf-token', ''), login.csrf):
            raise HTTPException(403, '会话校验失败，请刷新页面重试')
    request.state.login = login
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
    return {'id': user.id, 'username': user.username, 'name': user.name, 'role': user.role,
            'is_super_admin': bool(getattr(user, 'is_super_admin', False)),
            'active': user.active, 'passcode_member': not bool(user.password)}

