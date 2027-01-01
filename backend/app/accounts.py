"""Durable account identities, independent of the currently selected team."""
import os
import secrets
import time

from fastapi import APIRouter, Depends, HTTPException, Request, Response
from pydantic import BaseModel, ConfigDict, Field
from sqlalchemy import delete, select, update
from sqlalchemy.exc import IntegrityError

from .db import (AccessSession, AccountSession, Audit, LoginSession, TeamAdmin, User)
from .memberships import ensure_member, redeem_invite
from .security import (account_teams, current_identity, current_user, db_session,
                       has_team_grant, hash_password, login_key, team_passphrase_hash, token_hash,
                       user_view, verify_password)
from .services import audit, workspace_lock

router = APIRouter(prefix='/api/auth')
session = Depends(db_session, scope='function')
identity = Depends(current_identity, scope='function')
ACCESS_SECONDS = 30 * 86400
ADMIN_SECONDS = 12 * 3600


class Credentials(BaseModel):
    model_config = ConfigDict(extra='forbid', str_strip_whitespace=True)
    username: str = Field(min_length=1, max_length=80)
    password: str = Field(min_length=1, max_length=256)


class Profile(Credentials):
    username: str = Field(pattern=r'^[a-zA-Z0-9][a-zA-Z0-9_.-]{2,63}$')
    name: str = Field(min_length=1, max_length=50)
    password: str = Field(min_length=10, max_length=256)


class Registration(Profile):
    invite: str = Field(default='', max_length=128)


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


def team_view(db, team):
    return {'id': team.id, 'slug': team.slug, 'name': team.name, 'profile': team.profile,
            'latest_release': team.latest_release, 'active': team.active, 'legacy_access': team.legacy_access,
            'access_configured': bool(team_passphrase_hash(db, team))}


def set_session_cookie(response, name, token, seconds):
    response.set_cookie(name, token, httponly=True, secure=os.getenv('COOKIE_SECURE', 'false').lower() == 'true',
                        samesite='strict', max_age=seconds, path='/')


def _view(db, user, access, login, team):
    personal = isinstance(access, AccountSession)
    user._elevated = isinstance(login, LoginSession)
    teams = []
    if personal:
        grants = set(db.scalars(select(TeamAdmin.team_id).where(TeamAdmin.user_id == user.id)))
        teams = [{**team_view(db, row), 'can_manage': row.id in grants or user.is_super_admin}
                 for row in account_teams(db, user)]
        selected = next((row for row in teams if team and row['id'] == team.id), None)
    else:
        selected = team_view(db, team)
    return {'user': user_view(user), 'csrf': login.csrf, 'account': personal, 'team': selected, 'teams': teams}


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
            key = token_hash(previous)
            old = db.get(AccountSession, key) or db.get(AccessSession, key)
    seconds, admin_seconds = ACCESS_SECONDS, ADMIN_SECONDS
    if old:
        if isinstance(old, AccountSession) and previous_login:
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
    return _view(db, user, access, login, team)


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


def _save_profile(db, body, *, visitor=None):
    username = body.username.lower()
    if db.scalar(select(User.id).where(User.username == username)):
        raise HTTPException(409, '账号已存在，请使用其他账号名')
    values = dict(username=username, name=body.name, password=hash_password(body.password))
    try:
        if visitor is None:
            user = User(**values, role='member')
            db.add(user)
        else:
            # Only upgrade the very same authenticated visitor. No lookup by
            # display name, review alias or old team passphrase is sufficient.
            changed = db.execute(update(User).where(User.id == visitor.id, User.active.is_(True),
                                User.role == 'member', User.password == '').values(**values))
            if changed.rowcount != 1:
                raise HTTPException(409, '原成员身份已变化，请重新登录')
            user = visitor
            db.refresh(user)
        db.flush()
    except IntegrityError as exc:
        raise HTTPException(409, '账号已存在，请使用其他账号名') from exc
    return user


@router.post('/register')
def register(body: Registration, request: Request, response: Response, db=session):
    user = _save_profile(db, body)
    team = redeem_invite(db, user, body.invite) if body.invite else None
    if team:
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


@router.post('/upgrade')
def upgrade(body: Profile, request: Request, response: Response,
            user=Depends(current_user, scope='function'), db=session):
    access = request.state.access
    if not isinstance(access, AccessSession) or user.id != access.user_id or user.password:
        raise HTTPException(403, '请先使用原口令成员身份，退出管理员后再升级')
    team = request.state.team
    ensure_member(db, team.id, user.id)
    if not db.scalar(select(AccessSession.id).where(AccessSession.id == access.id,
                      AccessSession.user_id == user.id, AccessSession.expires > int(time.time()))):
        raise HTTPException(401, '原成员登录已失效，请重新登录')
    _save_profile(db, body, visitor=user)
    if user.review_as_id and not user.review_as_team_id:
        user.review_as_team_id = team.id
    # No other device may keep an old passphrase session for this identity.
    db.execute(delete(AccessSession).where(AccessSession.user_id == user.id, AccessSession.id != access.id))
    audit(db, user, 'account.upgrade', user.id, team_id=team.id)
    return _issue(request, response, db, user, team)


def _require_account(request):
    if not isinstance(request.state.access, AccountSession):
        raise HTTPException(403, '请先使用个人账号登录')


@router.post('/join')
def join(body: Join, request: Request, response: Response, user=identity, db=session):
    _require_account(request)
    team = redeem_invite(db, user, body.code)
    return _issue(request, response, db, user, team, elevated=user._elevated)


@router.post('/switch')
def switch(body: Switch, request: Request, response: Response, user=identity, db=session):
    _require_account(request)
    team = next((row for row in account_teams(db, user) if row.id == body.team_id), None)
    if not team:
        raise HTTPException(403, '无法进入该团队，请检查成员资格')
    return _issue(request, response, db, user, team, elevated=user._elevated)


@router.post('/login')
def login(body: Credentials, request: Request, response: Response,
          member=Depends(current_user, scope='function'), db=session):
    access, team = request.state.access, request.state.team
    user = _check_credentials(request, db, body, admin_only=True)
    if isinstance(access, AccountSession) and user.id != access.user_id:
        raise HTTPException(403, '请使用当前个人账号确认管理权限')
    if not has_team_grant(db, user, team.id):
        raise HTTPException(403, '该管理员账号未被授权管理当前团队')
    if isinstance(access, AccessSession):
        # Historical voting deduplication, never an ownership or access grant.
        workspace_lock(db, team.id)
        db.execute(update(User).where(User.id == access.user_id, User.review_as_id.is_(None))
                   .values(review_as_id=user.id, review_as_team_id=team.id))
    _remove_admin(request, response, db, access)
    login = _admin_session(response, db, access, user)
    audit(db, user, 'auth.login', user.id, team_id=team.id)
    return _view(db, user, access, login, team)


@router.get('/me')
def me(request: Request, user=identity, db=session):
    return _view(db, user, request.state.access, request.state.login, request.state.team)


@router.post('/logout')
def logout(request: Request, response: Response, user=identity, db=session):
    access = request.state.access
    _remove_admin(request, response, db, access)
    return _view(db, db.get(User, access.user_id), access, access, request.state.team)


@router.post('/leave')
def leave(request: Request, response: Response, user=identity, db=session):
    db.delete(request.state.access)
    _remove_admin(request, response, db, request.state.access)
    response.delete_cookie('review_access', path='/')
    return {'ok': True}


@router.post('/name')
def member_name(body: MemberName, request: Request, user=identity, db=session):
    if user.password and not isinstance(request.state.access, AccountSession):
        raise HTTPException(403, '请使用个人账号登录后修改署名')
    user.name = body.name
    if request.state.team_id:
        audit(db, user, 'access.name', user.id, team_id=request.state.team_id)
    return user_view(user)


@router.post('/password')
def password(body: PasswordChange, request: Request, response: Response, user=identity, db=session):
    if not user.password:
        raise HTTPException(403, '请先升级为个人账号')
    if not verify_password(body.current, user.password):
        raise HTTPException(400, '当前密码不正确')
    user.password = hash_password(body.password)
    db.execute(delete(LoginSession).where(LoginSession.user_id == user.id))
    db.execute(delete(AccountSession).where(AccountSession.user_id == user.id))
    response.delete_cookie('review_session', path='/')
    if isinstance(request.state.access, AccountSession):
        response.delete_cookie('review_access', path='/')
    if request.state.team_id:
        audit(db, user, 'auth.password', user.id, team_id=request.state.team_id)
    return {'ok': True}
