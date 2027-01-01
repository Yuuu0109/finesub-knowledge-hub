"""Durable account identities, independent of the currently selected team."""
import os
import secrets
import time

from fastapi import APIRouter, Depends, HTTPException, Request, Response
from pydantic import BaseModel, ConfigDict, Field, model_validator
from pydantic_core import PydanticCustomError
from sqlalchemy import delete, select
from sqlalchemy.exc import IntegrityError

from .db import AccountSession, Audit, LoginSession, TeamAdmin, User
from .memberships import redeem_invite
from .security import (account_teams, current_identity, current_user, db_session,
                       has_team_grant, hash_password, login_key, token_hash, user_view, verify_password)
from .services import audit

router = APIRouter(prefix='/api/auth')
session = Depends(db_session, scope='function')
identity = Depends(current_identity, scope='function')
ACCESS_SECONDS = 30 * 86400
ADMIN_SECONDS = 12 * 3600


class Credentials(BaseModel):
    model_config = ConfigDict(extra='forbid', str_strip_whitespace=True)
    username: str = Field(min_length=1, max_length=80)
    password: str = Field(min_length=1, max_length=256)


class Registration(Credentials):
    username: str = Field(pattern=r'^[a-zA-Z0-9][a-zA-Z0-9_.-]{2,63}$')
    password: str = Field(min_length=10, max_length=256, repr=False)
    invite: str = Field(min_length=1, max_length=128, repr=False)

    @model_validator(mode='before')
    @classmethod
    def registration_fields(cls, data):
        if isinstance(data, dict):
            if not isinstance(data.get('invite'), str) or not data['invite'].strip():
                raise PydanticCustomError('invite_required', '请输入团队口令')
            # Older clients also sent a nickname. All other extra fields remain forbidden.
            if 'name' in data:
                data = data.copy()
                del data['name']
        return data


class Join(BaseModel):
    model_config = ConfigDict(extra='forbid', str_strip_whitespace=True)
    code: str = Field(min_length=1, max_length=128)


class Switch(BaseModel):
    model_config = ConfigDict(extra='forbid')
    team_id: str = Field(min_length=1, max_length=32)


class MemberName(BaseModel):
    model_config = ConfigDict(extra='forbid', str_strip_whitespace=True)
    name: str = Field(min_length=1, max_length=80)


class PasswordChange(BaseModel):
    model_config = ConfigDict(extra='forbid', str_strip_whitespace=True)
    current: str = Field(max_length=256)
    password: str = Field(min_length=10, max_length=256)


def team_view(team):
    return {'id': team.id, 'slug': team.slug, 'name': team.name, 'profile': team.profile,
            'latest_release': team.latest_release, 'active': team.active}


def set_session_cookie(response, name, token, seconds):
    response.set_cookie(name, token, httponly=True, secure=os.getenv('COOKIE_SECURE', 'false').lower() == 'true',
                        samesite='strict', max_age=seconds, path='/')


def _view(db, user, login, team):
    user._elevated = isinstance(login, LoginSession)
    grants = set(db.scalars(select(TeamAdmin.team_id).where(TeamAdmin.user_id == user.id)))
    teams = [{**team_view(row), 'can_manage': row.id in grants or user.is_super_admin}
             for row in account_teams(db, user)]
    selected = next((row for row in teams if team and row['id'] == team.id), None)
    return {'user': user_view(user), 'csrf': login.csrf, 'account': True, 'team': selected, 'teams': teams}


def _remove_admin(request, response, db, access):
    old = request.cookies.get('review_session')
    if old:
        db.execute(delete(LoginSession).where(LoginSession.id == login_key(access, old)))
    response.delete_cookie('review_session', path='/')


def _admin_session(response, db, access, user, seconds=ADMIN_SECONDS):
    token = secrets.token_urlsafe(48)
    login = LoginSession(id=login_key(access, token), user_id=user.id, access_id=access.id,
                         team_id=access.team_id, csrf=secrets.token_urlsafe(32),
                         expires=int(time.time()) + seconds)
    db.add(login)
    set_session_cookie(response, 'review_session', token, seconds)
    return login


def _issue(request, response, db, user, team, *, elevated=False):
    # Keep the existing desktop cookie vault. Rotating both access and CSRF on
    # a team change makes an in-flight form for a previous team invalid.
    now = int(time.time())
    old = getattr(request.state, 'access', None)
    previous_login = getattr(request.state, 'login', None)
    if old is None:
        previous = request.cookies.get('review_access')
        if previous:
            old = db.get(AccountSession, token_hash(previous))
    seconds, admin_seconds = ACCESS_SECONDS, ADMIN_SECONDS
    if old:
        if previous_login:
            seconds = old.expires - now
            if seconds <= 0:
                raise HTTPException(401, '登录已过期')
            if isinstance(previous_login, LoginSession):
                admin_seconds = previous_login.expires - now
            # Only one concurrent switch may consume this credential.
            removed = db.execute(delete(AccountSession).where(AccountSession.id == old.id))
            if removed.rowcount != 1:
                raise HTTPException(409, '登录状态已变化，请重新登录')
        else:
            db.delete(old)
        _remove_admin(request, response, db, old)
    else:
        response.delete_cookie('review_session', path='/')
    token = secrets.token_urlsafe(48)
    access = AccountSession(id=token_hash(token), user_id=user.id, team_id=team.id if team else None,
                            csrf=secrets.token_urlsafe(32), expires=now + seconds)
    db.add(access)
    set_session_cookie(response, 'review_access', token, seconds)
    login = access
    if elevated and admin_seconds > 0 and team and has_team_grant(db, user, team.id):
        login = _admin_session(response, db, access, user, admin_seconds)
    return _view(db, user, login, team)


def _check_credentials(request, db, body, *, admin_only=False):
    user = db.scalar(select(User).where(User.username == body.username.lower()))
    if (user and user.active and user.password and verify_password(body.password, user.password)
            and (not admin_only or user.role == 'admin' or db.scalar(
                select(TeamAdmin.id).where(TeamAdmin.user_id == user.id).limit(1)))):
        return user
    source = token_hash('auth:' + (request.client.host if request.client else ''))
    recent = db.scalars(select(Audit).where(Audit.action == 'auth.failure', Audit.target_id == source)
                        .order_by(Audit.created_at.desc()).limit(10))
    if sum(a.detail.get('time', 0) > time.time() - 900 for a in recent) >= 10:
        raise HTTPException(429, '登录尝试过多，请 15 分钟后重试')
    db.add(Audit(team_id=getattr(request.state, 'team_id', None) or '', action='auth.failure',
                 target_id=source, detail={'time': time.time()}))
    db.commit()
    raise HTTPException(401, '账号或密码错误，或账号已停用')


@router.post('/register')
def register(body: Registration, request: Request, response: Response, db=session):
    username = body.username.lower()
    if db.scalar(select(User.id).where(User.username == username)):
        raise HTTPException(409, '账号已存在，请使用其他账号名')
    user = User(username=username, name=body.username, password=hash_password(body.password), role='member')
    db.add(user)
    try:
        db.flush()
    except IntegrityError as exc:
        raise HTTPException(409, '账号已存在，请使用其他账号名') from exc
    # Flush only. The account, locked invite redemption and session commit together.
    team = redeem_invite(db, user, body.invite)
    audit(db, user, 'account.register', user.id, team_id=team.id)
    return _issue(request, response, db, user, team)


@router.post('/sign-in')
def sign_in(body: Credentials, request: Request, response: Response, db=session):
    user = _check_credentials(request, db, body)
    teams = account_teams(db, user)
    team = teams[0] if teams else None
    db.execute(delete(AccountSession).where(AccountSession.expires <= int(time.time())))
    db.execute(delete(LoginSession).where(LoginSession.expires <= int(time.time())))
    if team:
        audit(db, user, 'auth.login', user.id, team_id=team.id)
    return _issue(request, response, db, user, team, elevated=True)


@router.post('/join')
def join(body: Join, request: Request, response: Response, user=identity, db=session):
    team = redeem_invite(db, user, body.code)
    return _issue(request, response, db, user, team, elevated=user._elevated)


@router.post('/switch')
def switch(body: Switch, request: Request, response: Response, user=identity, db=session):
    team = next((row for row in account_teams(db, user) if row.id == body.team_id), None)
    if not team:
        raise HTTPException(403, '无法进入该团队，请检查成员资格')
    return _issue(request, response, db, user, team, elevated=user._elevated)


@router.post('/login')
def login(body: Credentials, request: Request, response: Response,
          member=Depends(current_user, scope='function'), db=session):
    access, team = request.state.access, request.state.team
    user = _check_credentials(request, db, body, admin_only=True)
    if user.id != member.id:
        raise HTTPException(403, '请使用当前个人账号确认管理权限')
    if not has_team_grant(db, user, team.id):
        raise HTTPException(403, '该管理员账号未被授权管理当前团队')
    _remove_admin(request, response, db, access)
    login = _admin_session(response, db, access, user)
    audit(db, user, 'auth.login', user.id, team_id=team.id)
    return _view(db, user, login, team)


@router.get('/me')
def me(request: Request, user=identity, db=session):
    return _view(db, user, request.state.login, request.state.team)


@router.post('/logout')
def logout(request: Request, response: Response, user=identity, db=session):
    access = request.state.access
    _remove_admin(request, response, db, access)
    return _view(db, user, access, request.state.team)


@router.post('/leave')
def leave(request: Request, response: Response, user=identity, db=session):
    db.delete(request.state.access)
    _remove_admin(request, response, db, request.state.access)
    response.delete_cookie('review_access', path='/')
    return {'ok': True}


@router.post('/name')
def member_name(body: MemberName, request: Request, user=identity, db=session):
    user.name = body.name
    if request.state.team_id:
        audit(db, user, 'access.name', user.id, team_id=request.state.team_id)
    return user_view(user)


@router.post('/password')
def password(body: PasswordChange, request: Request, response: Response, user=identity, db=session):
    if not verify_password(body.current, user.password):
        raise HTTPException(400, '当前密码不正确')
    user.password = hash_password(body.password)
    db.execute(delete(LoginSession).where(LoginSession.user_id == user.id))
    db.execute(delete(AccountSession).where(AccountSession.user_id == user.id))
    response.delete_cookie('review_session', path='/')
    response.delete_cookie('review_access', path='/')
    if request.state.team_id:
        audit(db, user, 'auth.password', user.id, team_id=request.state.team_id)
    return {'ok': True}
