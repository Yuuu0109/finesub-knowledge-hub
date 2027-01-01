import difflib
import re
import secrets
import time
from collections import Counter
from contextlib import asynccontextmanager
from urllib.parse import quote
from typing import Literal

from fastapi import Depends, FastAPI, File, Form, HTTPException, Query, Request, Response, UploadFile
from fastapi.exceptions import RequestValidationError
from fastapi.exception_handlers import request_validation_exception_handler
from fastapi.responses import JSONResponse
from pydantic import BaseModel, ConfigDict, Field
from sqlalchemy import and_, delete, func, or_, select, text, update
from sqlalchemy.orm import load_only

from . import accounts, compat, contributions, materials, memberships, merges, native, quick, structured_push
from .accounts import set_session_cookie, team_view
from .db import (AccessGate, AccessSession, AccountSession, Asset, Audit, Batch, DEFAULT_TEAM_ID, Decision, Entry, ImportItem,
                 Job, LoginSession, Notice, Release, Review, Revision, Team, TeamAdmin, TeamMember, User, Workspace,
                 init_db, now, team_author_ids)
from .security import (access_session, accessible_user_ids, admin, can_manage_team, current_team_id, current_user, db_session,
                       hash_password, login_key, resolve_team, super_admin, team_passphrase_hash, token_hash, user_view,
                       verify_password)
from .services import (admins, audit, check_profile_change, compatibility_baseline, confirm_batch, current_revisions,
                       decide, get_team, new_revision, notify, prepare_release, publication_candidates, require,
                       require_in_team, revision_view, rollback_plan, snapshot, sync_default_workspace, workspace_lock)


@asynccontextmanager
async def lifespan(app):
    init_db()
    yield


app = FastAPI(title='FineSub Knowledge Hub', version='0.5.0', lifespan=lifespan, docs_url=None, redoc_url=None)


@app.exception_handler(RequestValidationError)
async def validation_error(request: Request, exc: RequestValidationError):
    if request.url.path.startswith(('/api/auth/', '/api/team', '/api/users')):
        # Validation errors can include the entire submitted credential or invite.
        errors = [{k: error[k] for k in ('loc', 'msg', 'type')} for error in exc.errors()]
        return JSONResponse(status_code=422, content={'detail': errors})
    return await request_validation_exception_handler(request, exc)


def security_headers(response, path):
    response.headers['X-Content-Type-Options'] = 'nosniff'
    response.headers['X-Frame-Options'] = 'DENY'
    response.headers['Referrer-Policy'] = 'same-origin'
    response.headers['Content-Security-Policy'] = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'self'"
    if path.startswith('/api/'):
        response.headers['Cache-Control'] = 'no-store'
    return response


@app.middleware('http')
async def security_headers_middleware(request, call_next):
    if request.method in ('POST', 'PUT', 'PATCH'):
        length = request.headers.get('content-length')
        if length is None:
            return security_headers(Response('Content-Length required', status_code=411), request.url.path)
        upload = (request.url.path in ('/api/imports', '/api/contributions/preview', '/api/contributions/submit',
                                       '/api/contributions/baseline')
                  or (request.url.path.startswith('/api/merge-sessions/') and request.url.path.endswith('/sources')))
        if len(length) > 12 or not length.isdecimal() or int(length) > (32 if upload else 3) * 1024 * 1024:
            return security_headers(Response('Request body too large', status_code=413), request.url.path)
    return security_headers(await call_next(request), request.url.path)


class Payload(BaseModel):
    model_config = ConfigDict(extra='forbid', str_strip_whitespace=True)


class Enter(Payload):
    passphrase: str = Field(min_length=1, max_length=256)
    team: str = Field(default=DEFAULT_TEAM_ID, min_length=1, max_length=64)
    model_config = ConfigDict(extra='forbid')


class TeamCreate(Payload):
    slug: str = Field(pattern=r'^[a-z0-9][a-z0-9_-]{1,48}$')
    name: str = Field(min_length=1, max_length=100)
    profile: Literal['legacy-preserve', 'finesub-code-v17', 'finesub-0.5.1', 'finesub-0.6.0', 'finesub-0.9.0', 'finesub-0.10.0'] = 'finesub-0.9.0'
    passphrase: str | None = Field(default=None, min_length=10, max_length=256)
    admin_ids: list[str] = Field(default_factory=list, max_length=50)


class TeamUpdate(Payload):
    name: str = Field(min_length=1, max_length=100)
    profile: Literal['legacy-preserve', 'finesub-code-v17', 'finesub-0.5.1', 'finesub-0.6.0', 'finesub-0.9.0', 'finesub-0.10.0']
    active: bool = True


class TeamPassphrasePayload(Payload):
    passphrase: str = Field(min_length=10, max_length=256)
    model_config = ConfigDict(extra='forbid')


class TeamAdminsPayload(Payload):
    user_ids: list[str] = Field(default_factory=list, max_length=100)


class NewUser(Payload):
    username: str = Field(pattern=r'^[A-Za-z0-9_.-]{3,80}$')
    name: str = Field(min_length=1, max_length=80)
    password: str = Field(min_length=10, max_length=256)
    role: Literal['admin', 'member'] = 'member'


class UserUpdate(Payload):
    active: bool
    role: Literal['admin', 'member']


class ReviewPayload(Payload):
    revision_id: str
    verdict: Literal['approve', 'changes', 'reject', 'evidence', 'reply']
    body: str = Field(min_length=1, max_length=15000)
    quote: str = Field(default='', max_length=10000)
    suggestion: str = Field(default='', max_length=50000)
    evidence: str = Field(default='', max_length=10000)
    parent_id: str | None = None


class RevisionPayload(Payload):
    base_revision: str
    content: str = Field(max_length=2_000_000)
    source: str = Field(default='', max_length=10000)
    operation: Literal['upsert', 'delete'] = 'upsert'
    model_config = ConfigDict(extra='forbid', str_strip_whitespace=False)  # Preserve source Markdown byte semantics.


class DecisionPayload(Payload):
    revision_id: str
    status: Literal['pending', 'approved', 'rejected', 'needs_changes']
    reason: str = Field(default='', max_length=10000)


class Selection(Payload):
    item_ids: list[str] = Field(min_length=1, max_length=2000)
    auto_approve: bool = False


class ReleasePayload(Payload):
    name: str = Field(min_length=1, max_length=120)
    notes: str = Field(default='', max_length=10000)
    revision_ids: list[str] = Field(default_factory=list, max_length=2000)
    rollback_id: str | None = None
    expected_parent: str | None = Field(default=None, max_length=32)


class ResolutionPayload(Payload):
    resolution: Literal['open', 'accepted', 'partial', 'declined', 'more_evidence']
    note: str = Field(min_length=1, max_length=10000)


class Assignment(Payload):
    user_id: str | None = None


class SettingsPayload(Payload):
    name: str = Field(min_length=1, max_length=100)
    profile: Literal['legacy-preserve', 'finesub-code-v17', 'finesub-0.5.1', 'finesub-0.6.0', 'finesub-0.9.0', 'finesub-0.10.0']


@app.get('/api/health')
def health(db=Depends(db_session, scope='function')):
    db.execute(text('SELECT 1'))
    return {'status': 'ok', 'version': app.version}


@app.get('/api/bootstrap')
def bootstrap(db=Depends(db_session, scope='function')):
    active_teams = db.scalars(select(Team).where(Team.active.is_(True), Team.legacy_access.is_(True)).order_by(Team.created_at, Team.id)).all()
    default_team = db.get(Team, DEFAULT_TEAM_ID)
    default_configured = bool(team_passphrase_hash(db, default_team)) if default_team else (db.get(AccessGate, 1) is not None)
    return {'account_auth': True, 'initialized': bool(db.scalar(select(User.id).where(User.role == 'admin', User.active.is_(True)).limit(1))),
            'access_configured': default_configured,
            'multi_team': len(active_teams) > 1,
            'teams': [{'id': t.id, 'slug': t.slug, 'name': t.name,
                       'access_configured': bool(team_passphrase_hash(db, t))} for t in active_teams]}


@app.post('/api/auth/enter')
def enter(body: Enter, request: Request, response: Response, db=Depends(db_session, scope='function')):
    team = resolve_team(db, body.team)
    if not team.legacy_access:
        raise HTTPException(403, '该团队仅支持个人账号，请使用邀请码加入')
    stored_hash = team_passphrase_hash(db, team)
    if not stored_hash:
        raise HTTPException(503, '访问口令尚未设置，请联系管理员')
    identity = token_hash(f'access:{team.id}:' + (request.client.host if request.client else ''))
    if not verify_password(body.passphrase, stored_hash):
        # Throttle failures only: a correct passphrase must never be locked out
        # by somebody else's guesses from the same address.
        recent = db.scalars(select(Audit).where(Audit.action == 'access.failure', Audit.target_id == identity)
                            .order_by(Audit.created_at.desc()).limit(10)).all()
        if len([a for a in recent if a.detail.get('time', 0) > time.time() - 900]) >= 10:
            raise HTTPException(429, '口令尝试过多，请 15 分钟后重试')
        db.add(Audit(team_id=team.id, action='access.failure', target_id=identity, detail={'time': time.time()}))
        db.commit()
        raise HTTPException(401, '访问口令不正确')
    team = workspace_lock(db, team.id)
    if team.id == DEFAULT_TEAM_ID:
        db.expire_all()
    if not team.active or not team.legacy_access or team_passphrase_hash(db, team) != stored_hash:
        raise HTTPException(403, '团队访问方式已变更，请重新登录')
    previous = member = None
    try:
        previous, old_member = access_session(request, db)
        same_team = (previous.team_id or DEFAULT_TEAM_ID) == team.id
        db.delete(previous)
        if same_team and isinstance(previous, AccessSession):
            member = old_member
    except HTTPException:
        pass
    if member is None:
        suffix = secrets.token_hex(8)
        member = User(username='visitor-' + suffix, name='成员 ' + suffix[:6], password='', role='member')
        db.add(member)
        db.flush()
    memberships.ensure_member_in_locked_team(db, team, member.id)
    token, csrf = secrets.token_urlsafe(48), secrets.token_urlsafe(32)
    seconds = 30 * 86400
    db.add(AccessSession(id=token_hash(token), user_id=member.id, team_id=team.id, csrf=csrf, expires=int(time.time()) + seconds))
    set_session_cookie(response, 'review_access', token, seconds)
    old_token = request.cookies.get('review_session')
    if old_token:
        db.execute(delete(LoginSession).where(LoginSession.id == login_key(previous, old_token)))
    response.delete_cookie('review_session', path='/')
    audit(db, member, 'access.enter', member.id, team_id=team.id)
    return {'user': user_view(member), 'csrf': csrf, 'team': team_view(db, team), 'account': False}


@app.get('/api/users')
def users(request: Request, user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    show_accounts = user.is_super_admin and can_manage_team(db, user, team_id)
    active = accessible_user_ids(db, team_id)
    related = active | set(db.scalars(select(TeamMember.user_id).where(TeamMember.team_id == team_id)))
    related.update(db.scalars(select(TeamAdmin.user_id).where(TeamAdmin.team_id == team_id)))
    authors = team_author_ids().subquery()
    # A past author is still needed for attribution. Assignments, notice
    # recipients or audit strings alone must not disclose another account.
    rows = db.scalars(select(User).where(or_(
        User.id.in_(related), User.id.in_(select(authors.c.user_id).where(authors.c.team_id == team_id))
    )).order_by(User.created_at, User.id))
    return [{**user_view(row), 'role': row.role}
            if show_accounts and row.id in related
            else {'id': row.id, 'name': row.name, 'active': row.id in active} for row in rows]


class MemberRole(Payload):
    role: Literal['admin', 'member']


class CloseLegacyAccess(Payload):
    enabled: bool = Field(strict=True)
    confirm: bool = Field(strict=True)


def _locked_account(db, user_id):
    row = db.get(User, user_id, populate_existing=True, with_for_update=True)
    if row is None:
        raise HTTPException(404, '账号不存在')
    return row


def _revoke_team_grant(db, grant):
    # A later appointment must not revive this team's old administrator login.
    db.execute(delete(LoginSession).where(
        LoginSession.team_id == grant.team_id, LoginSession.user_id == grant.user_id))
    db.delete(grant)


@app.post('/api/users')
def create_user(body: NewUser, request: Request, user=Depends(super_admin, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    workspace_lock(db, team_id)
    if db.scalar(select(User.id).where(User.username == body.username.lower())):
        raise HTTPException(409, '账号已存在')
    row = User(username=body.username.lower(), name=body.name, password=hash_password(body.password), role=body.role)
    db.add(row)
    db.flush()
    if body.role == 'admin':
        db.add(TeamAdmin(team_id=team_id, user_id=row.id))
    else:
        db.add(TeamMember(team_id=team_id, user_id=row.id))
    audit(db, user, 'user.create', row.id, team_id=team_id, role=row.role)
    return user_view(row)


@app.patch('/api/users/{user_id}')
def change_user(user_id: str, body: UserUpdate, request: Request, user=Depends(super_admin, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    workspace_lock(db, team_id)
    row = _locked_account(db, user_id)
    if row.id == user.id and (not body.active or body.role != 'admin'):
        raise HTTPException(409, '不能在当前会话停用自己或取消自己的管理员权限')
    if body.role == 'admin' and (not row.password or row.role != 'admin'):
        raise HTTPException(409, '请在团队成员中任命已有密码的账号为团队管理员')
    if row.is_super_admin and body.role != 'admin':
        raise HTTPException(409, '不能通过此入口取消超级管理员身份')
    if row.role == 'admin' and body.role == 'member':
        # This legacy action explicitly demotes the whole independent account.
        # Leaving its grants in place would keep it elevated as a member.
        db.execute(delete(TeamAdmin).where(TeamAdmin.user_id == row.id))
    row.active, row.role = body.active, body.role
    db.execute(delete(LoginSession).where(LoginSession.user_id == row.id))
    if not row.active:
        db.execute(delete(AccountSession).where(AccountSession.user_id == row.id))
        db.execute(delete(AccessSession).where(AccessSession.user_id == row.id))
    audit(db, user, 'user.update', row.id, team_id=team_id, active=row.active, role=row.role)
    return {**user_view(row), 'role': row.role}


@app.patch('/api/team/members/{user_id}/role')
def set_member_role(user_id: str, body: MemberRole, request: Request, user=Depends(super_admin, scope='function'),
                    db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    workspace_lock(db, team_id)
    member = db.scalar(select(TeamMember).where(TeamMember.team_id == team_id, TeamMember.user_id == user_id))
    grant = db.scalar(select(TeamAdmin).where(TeamAdmin.team_id == team_id, TeamAdmin.user_id == user_id))
    if not member and not grant:
        raise HTTPException(404, '当前团队中没有此成员')
    target = _locked_account(db, user_id)
    if target.id == user.id or target.is_super_admin:
        raise HTTPException(409, '不能通过团队任免修改超级管理员身份')
    if not target.password:
        raise HTTPException(409, '口令成员需先升级为独立账号')
    if body.role == 'admin':
        if not target.active or (member and not member.active):
            raise HTTPException(409, '停用中的账号或成员不能担任团队管理员')
        if not grant:
            db.add(TeamAdmin(team_id=team_id, user_id=user_id))
    elif grant:
        _revoke_team_grant(db, grant)
    audit(db, user, 'team.member.role', user_id, team_id=team_id, role=body.role)
    return {'user_id': user_id, 'role': body.role}


@app.get('/api/teams')
def list_teams(request: Request, user=Depends(admin, scope='function'), db=Depends(db_session, scope='function')):
    rows = db.scalars(select(Team).order_by(Team.created_at, Team.id)).all()
    if not user.is_super_admin:
        rows = [t for t in rows if can_manage_team(db, user, t.id)]
    grants = db.scalars(select(TeamAdmin).where(TeamAdmin.team_id.in_([t.id for t in rows])))
    by_team = {}
    for g in grants:
        by_team.setdefault(g.team_id, []).append(g.user_id)
    return [{**team_view(db, t), 'admin_ids': by_team.get(t.id, []),
             'current': t.id == current_team_id(request)} for t in rows]


def _assign_team_admins(db, team_id, requested):
    existing = {g.user_id: g for g in db.scalars(select(TeamAdmin).where(TeamAdmin.team_id == team_id))}
    selected = set(requested)
    for user_id in sorted(existing.keys() | selected):
        account = _locked_account(db, user_id)
        if user_id in existing:
            if account.is_super_admin:
                selected.add(user_id)
            elif user_id not in selected:
                _revoke_team_grant(db, existing[user_id])
            continue
        # Only an independent legacy administrator can receive a new grant
        # through bulk assignment. Ordinary members use /team/members/.../role.
        if not account.active or not account.password or account.role != 'admin':
            raise HTTPException(422, '仅可分配已启用的独立管理员账号')
        member = db.scalar(select(TeamMember).where(TeamMember.team_id == team_id, TeamMember.user_id == user_id))
        if member and not member.active:
            raise HTTPException(409, '请先恢复本团队成员身份')
        db.add(TeamAdmin(team_id=team_id, user_id=user_id))
    return sorted(selected)


@app.post('/api/teams')
def create_team(body: TeamCreate, request: Request, user=Depends(super_admin, scope='function'), db=Depends(db_session, scope='function')):
    if db.scalar(select(Team.id).where(Team.slug == body.slug)):
        raise HTTPException(409, '团队标识已存在')
    team = Team(slug=body.slug, name=body.name, profile=body.profile, active=True,
                legacy_access=bool(body.passphrase),
                passphrase_hash=hash_password(body.passphrase) if body.passphrase else '')
    db.add(team)
    db.flush()
    admin_ids = _assign_team_admins(db, team.id, body.admin_ids)
    audit(db, user, 'team.create', team.id, team_id=team.id, slug=team.slug, profile=team.profile)
    return {**team_view(db, team), 'admin_ids': admin_ids}


@app.patch('/api/teams/{team_id}')
def update_team(team_id: str, body: TeamUpdate, user=Depends(super_admin, scope='function'), db=Depends(db_session, scope='function')):
    team = workspace_lock(db, team_id)
    if not body.active:
        if team.id == DEFAULT_TEAM_ID:
            raise HTTPException(409, '不能停用默认团队')
        active_count = db.scalar(select(func.count()).select_from(Team).where(Team.active.is_(True)))
        if active_count <= 1:
            raise HTTPException(409, '至少需要保留一个启用中的团队')
    check_profile_change(db, team, body.profile)
    team.name, team.profile, team.active = body.name, body.profile, body.active
    sync_default_workspace(db, team)
    if not team.active:
        db.execute(delete(LoginSession).where(LoginSession.team_id == team.id))
        db.execute(delete(AccessSession).where(AccessSession.team_id == team.id))
        db.execute(update(AccountSession).where(AccountSession.team_id == team.id).values(team_id=None))
    audit(db, user, 'team.update', team.id, team_id=team.id, **body.model_dump())
    return team_view(db, team)


@app.post('/api/team/legacy-access')
def close_legacy_access(body: CloseLegacyAccess, request: Request, user=Depends(super_admin, scope='function'),
                        db=Depends(db_session, scope='function')):
    if body.enabled or not body.confirm:
        raise HTTPException(409, '请确认关闭旧团队口令入口，关闭后不能重新开启')
    team = workspace_lock(db, current_team_id(request))
    if team.legacy_access:
        # Do not revoke existing sessions: members can still claim their
        # previous identity until that particular session expires.
        team.legacy_access = False
        audit(db, user, 'team.legacy_access.close', team.id, team_id=team.id)
    return {'ok': True, 'legacy_access': False}


@app.post('/api/teams/{team_id}/passphrase')
def set_team_passphrase(team_id: str, body: TeamPassphrasePayload, user=Depends(super_admin, scope='function'), db=Depends(db_session, scope='function')):
    team = workspace_lock(db, team_id)
    if not team.legacy_access:
        raise HTTPException(409, '旧团队口令入口已关闭')
    hashed = hash_password(body.passphrase)
    team.passphrase_hash = hashed
    if team.id == DEFAULT_TEAM_ID:
        gate = db.get(AccessGate, 1)
        if gate:
            gate.passphrase_hash = hashed
        else:
            db.add(AccessGate(id=1, passphrase_hash=hashed))
    db.execute(delete(AccessSession).where(AccessSession.team_id == team.id))
    audit(db, user, 'team.passphrase', team.id, team_id=team.id)
    return {'ok': True}


@app.put('/api/teams/{team_id}/admins')
def set_team_admins(team_id: str, body: TeamAdminsPayload, user=Depends(super_admin, scope='function'), db=Depends(db_session, scope='function')):
    team = workspace_lock(db, team_id)
    unique_ids = _assign_team_admins(db, team.id, body.user_ids)
    audit(db, user, 'team.admins', team.id, team_id=team.id, admin_ids=unique_ids)
    return {'team_id': team.id, 'admin_ids': unique_ids}


@app.get('/api/settings')
def settings(request: Request, user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    ws = get_team(db, current_team_id(request))
    return {'team_id': ws.id, 'slug': ws.slug, 'name': ws.name, 'profile': ws.profile,
            'profiles': compat.PROFILES, 'native_profiles': [p for p in native.SOURCES if native.configured(p)],
            'latest_release': ws.latest_release, 'legacy_access': ws.legacy_access}


@app.put('/api/settings')
def update_settings(body: SettingsPayload, request: Request, user=Depends(admin, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    ws = workspace_lock(db, team_id)
    check_profile_change(db, ws, body.profile)
    ws.name, ws.profile = body.name, body.profile
    sync_default_workspace(db, ws)
    audit(db, user, 'settings.update', ws.id, team_id=team_id, **body.model_dump())
    return {'ok': True}


@app.get('/api/dashboard')
def dashboard(request: Request, user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    revisions = current_revisions(db, team_id)
    counts = Counter(r.status for r in revisions)
    published = {e.id: e.published_revision for e in db.scalars(select(Entry).where(Entry.team_id == team_id)).all()}
    mine = db.scalar(select(func.count()).select_from(Entry).where(Entry.team_id == team_id, Entry.assignee_id == user.id))
    review_count = db.scalar(select(func.count()).select_from(Review).join(Revision, Revision.id == Review.revision_id).where(
        Revision.team_id == team_id, Review.verdict != 'reply'))
    recent = db.scalars(select(Batch).where(Batch.team_id == team_id).order_by(Batch.created_at.desc()).limit(5)).all()
    pending_publish = sum(r.status == 'approved' and published.get(r.entry_id) != r.id for r in revisions)
    return {'total': len(revisions), 'counts': dict(counts), 'mine': mine, 'reviews': review_count, 'pending_publish': pending_publish,
            'recent_batches': [{'id': b.id, 'name': b.name, 'status': b.status, 'source': b.source, 'created_at': b.created_at} for b in recent]}


@app.get('/api/entries')
def entries(request: Request, q: str = '', status: str = '', category: str = '', batch_id: str = '', mine: bool = False,
            reviewed: Literal['', 'yes', 'no'] = '', after: str = '', group_id: str = '',
            page: int = Query(1, ge=1), limit: int = Query(30, ge=1, le=100), user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    if after and page != 1:
        # Both define a starting point; applying the offset after the cursor
        # would silently skip items, so reject the mixture.
        raise HTTPException(422, '游标翻页（after）不能与 page 同时使用')
    query = select(Revision, Entry).join(Entry, Entry.current_revision == Revision.id).where(Entry.team_id == team_id)
    if q:
        term = '%' + q.replace('\\', '\\\\').replace('%', '\\%').replace('_', '\\_') + '%'
        query = query.where(or_(Revision.title.ilike(term, escape='\\'), Revision.aliases.ilike(term, escape='\\'), Revision.content.ilike(term, escape='\\'), Revision.source.ilike(term, escape='\\')))
    if status:
        query = query.where(Revision.status == status)
    if category:
        query = query.where(Revision.category == category)
    if batch_id:
        query = query.where(Revision.batch_id == batch_id)
    if mine:
        query = query.where(Entry.assignee_id == user.id)
    if group_id:
        query = query.where(Revision.group_id == group_id)
    own_review = select(Review.id).where(Review.revision_id == Revision.id,
                                       Review.author_id == user.id, Review.verdict != 'reply').exists()
    if reviewed:
        query = query.where(own_review if reviewed == 'yes' else ~own_review)
    if after:
        # The cursor remains valid after a decision, review or new revision removes
        # the current item from the queue. Offset pagination would skip its successor.
        cursor = require_in_team(db, Revision, after, team_id)
        query = query.where(or_(Revision.created_at < cursor.created_at,
                                and_(Revision.created_at == cursor.created_at, Revision.id > cursor.id)))
    total = db.scalar(select(func.count()).select_from(query.subquery()))
    rows = db.execute(query.order_by(Revision.created_at.desc(), Revision.id).offset((page - 1) * limit).limit(limit)).all()
    ids = [r.id for r, e in rows]
    counts = quick.independent_counts(db, [r for r, _ in rows])
    own_ids = set(db.scalars(select(Review.revision_id).where(Review.revision_id.in_(ids), Review.author_id == user.id, Review.verdict != 'reply')).all()) if ids else set()
    return {'total': total, 'page': page, 'items': [{**revision_view(r), 'assignee_id': e.assignee_id, 'review_count': counts.get(r.id, 0), 'my_review': r.id in own_ids, 'published': e.published_revision == r.id} for r, e in rows]}


@app.get('/api/entries/{entry_id}')
def entry_detail(entry_id: str, request: Request, revision_id: str = '', compare_to: Literal['previous', 'published'] = 'previous', user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    entry = require_in_team(db, Entry, entry_id, team_id)
    revision = require_in_team(db, Revision, revision_id or entry.current_revision, team_id)
    if revision.entry_id != entry.id:
        raise HTTPException(404, '版本不属于此词条')
    versions = db.scalars(select(Revision).where(Revision.entry_id == entry.id).order_by(Revision.number.desc())).all()
    records = db.scalars(select(Review).join(Revision, Review.revision_id == Revision.id).where(Revision.entry_id == entry.id).order_by(Review.created_at)).all()
    decisions = db.scalars(select(Decision).join(Revision, Decision.revision_id == Revision.id).where(Revision.entry_id == entry.id).order_by(Decision.created_at.desc())).all()
    authors = {row.author_id for row in records + decisions}
    people = dict(db.execute(select(User.id, User.name).where(User.id.in_(authors))).all())
    base_id = entry.published_revision if compare_to == 'published' else revision.parent_id
    old = db.get(Revision, base_id) if base_id else None
    related = db.scalars(select(Revision).join(Entry, Entry.current_revision == Revision.id).where(
        Entry.team_id == team_id, Revision.group_id == revision.group_id, Revision.entry_id != entry.id)).all() if revision.group_id else []
    diff = list(difflib.unified_diff((old.content if old else '').splitlines(), revision.content.splitlines(), fromfile=f'v{old.number}' if old else '新词条', tofile=f'v{revision.number}', lineterm=''))
    warnings, errors = compat.validate(revision.path, revision.content, get_team(db, team_id).profile,
                                        baseline=compatibility_baseline(db, revision)) if revision.operation != 'delete' else ([], [])
    aliases = set(re.split(r'[,、，]', revision.aliases)) - {''}
    if aliases and revision.category != 'style':
        # Narrow candidates in SQL, then confirm exact alias/title overlap.
        overlap = db.scalars(select(Revision).join(Entry, Entry.current_revision == Revision.id).where(
            Entry.team_id == team_id, Entry.id != entry.id, Revision.category != 'style',
            or_(Revision.title.in_(aliases), *[Revision.aliases.contains(alias, autoescape=True) for alias in aliases]))).all()
        for other in overlap:
            if aliases.intersection(set(re.split(r'[,、，]', other.aliases)) | {other.title}):
                warnings.append(f'别名与「{other.title}」有重叠，请核实是否同一对象')
    answers = quick.votes_for(db, [revision.id])[revision.id]
    summaries = {}
    if revision.origin.get('format') == structured_push.FORMAT and can_manage_team(db, user, team_id):
        summaries = structured_push.review_summaries(db, team_id, [revision.id])
    return {'quick_votes': [{'part': v.part, 'choice': v.choice, 'reason': v.reason} for v in answers],
            'entry': {**revision_view(revision), 'content': revision.content, 'origin': revision.origin, 'current_revision': entry.current_revision, 'assignee_id': entry.assignee_id,
                      **({'push_summary': summaries[revision.id]} if revision.id in summaries else {}),
                      'published': entry.published_revision == revision.id},
            'versions': [revision_view(r) for r in versions], 'diff': diff, 'warnings': warnings, 'errors': errors,
            'comparison': {'kind': compare_to, 'number': old.number if old else None, 'id': base_id},
            'related': [revision_view(r) for r in related],
            'reviews': [{**{k: getattr(r, k) for k in ('id', 'revision_id', 'parent_id', 'verdict', 'body', 'quote', 'suggestion', 'evidence', 'resolution', 'resolution_note', 'created_at', 'author_id')},
                         'author': people.get(r.author_id, '已停用成员'), 'stale': r.revision_id != entry.current_revision} for r in records],
            'decisions': [{**{k: getattr(d, k) for k in ('revision_id', 'status', 'reason', 'created_at')}, 'author': people.get(d.author_id)} for d in decisions]}


@app.post('/api/entries/{entry_id}/reviews')
def add_review(entry_id: str, body: ReviewPayload, request: Request, user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    workspace_lock(db, team_id)
    entry = require_in_team(db, Entry, entry_id, team_id)
    revision = require_in_team(db, Revision, body.revision_id, team_id)
    if revision.entry_id != entry.id:
        raise HTTPException(422, '版本不属于当前词条')
    if body.parent_id:
        parent = require(db, Review, body.parent_id)
        if parent.revision_id != revision.id or body.verdict != 'reply':
            raise HTTPException(422, '回复必须属于同一版本的讨论')
    elif body.verdict == 'reply':
        raise HTTPException(422, '回复需要指定原记录')
    if body.quote and body.quote not in revision.content:
        raise HTTPException(422, '引用文字不在所选版本中，请重新选择')
    # A vote that lands between the decision and publication must be seen.
    if (body.verdict in ('changes', 'reject', 'evidence') and revision.status == 'approved'
            and entry.current_revision == revision.id and entry.published_revision != revision.id
            and revision.author_id not in quick.linked_ids(db, user, team_id)):
        revision.status = 'pending'
        audit(db, user, 'quick.reopen', revision.id, team_id=team_id)
    record = Review(author_id=user.id, **body.model_dump())
    db.add(record)
    db.flush()
    recipients = admins(db, team_id)
    if body.parent_id:
        recipients.append(parent.author_id)
    mentions = re.findall(r'@([A-Za-z0-9_.-]{3,80})', body.body)
    if mentions:
        recipients.extend(db.scalars(select(User.id).where(User.username.in_(mentions), User.active.is_(True))).all())
    notify(db, recipients, f'{user.name}为「{revision.title}」提交了审核记录', entry.id, user.id, team_id=team_id)
    audit(db, user, 'review.record', record.id, team_id=team_id, revision_id=revision.id)
    return {'id': record.id, 'status': revision.status}


@app.patch('/api/reviews/{review_id}')
def resolve_review(review_id: str, body: ResolutionPayload, request: Request, user=Depends(admin, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    record = require(db, Review, review_id)
    revision = require_in_team(db, Revision, record.revision_id, team_id)
    record.resolution, record.resolution_note = body.resolution, body.note
    notify(db, [record.author_id], f'管理员已处理你对「{revision.title}」的意见', revision.entry_id, user.id, team_id=team_id)
    audit(db, user, 'review.resolve', record.id, team_id=team_id, **body.model_dump())
    return {'ok': True}


@app.post('/api/entries/{entry_id}/revisions')
def revise(entry_id: str, body: RevisionPayload, request: Request, user=Depends(admin, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    ws = workspace_lock(db, team_id)
    entry = require_in_team(db, Entry, entry_id, team_id)
    if entry.current_revision != body.base_revision:
        raise HTTPException(409, '内容已被其他管理员修改，请刷新后合并')
    if body.operation != 'delete':
        previous = db.get(Revision, entry.current_revision)
        _, errors = compat.validate(entry.path, body.content, ws.profile,
                                     baseline=previous.content if previous.operation != 'delete' else None)
        if errors:
            raise HTTPException(422, '；'.join(errors))
    previous = db.get(Revision, entry.current_revision)
    revision = new_revision(db, entry, body.content, user, body.source, previous.batch_id, body.operation, group_id=previous.group_id)
    if previous.origin:
        revision.origin = {**previous.origin, 'matched': False, 'edited_from': previous.id}
    audit(db, user, 'entry.revise', revision.id, team_id=team_id, operation=body.operation)
    return revision_view(revision)


@app.post('/api/entries/{entry_id}/decision')
def decision(entry_id: str, body: DecisionPayload, request: Request, user=Depends(admin, scope='function'), db=Depends(db_session, scope='function')):
    return decide(db, entry_id, body.revision_id, body.status, body.reason, user, team_id=current_team_id(request))


@app.put('/api/entries/{entry_id}/assignee')
def assign(entry_id: str, body: Assignment, request: Request, user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    workspace_lock(db, team_id)
    entry = require_in_team(db, Entry, entry_id, team_id)
    if not can_manage_team(db, user, team_id) and (body.user_id not in (None, user.id) or entry.assignee_id not in (None, user.id)):
        raise HTTPException(403, '普通成员只能认领未分配的任务或取消自己的认领')
    if body.user_id is not None and body.user_id not in accessible_user_ids(db, team_id):
        raise HTTPException(422, '只能分配给当前团队的有效成员')
    entry.assignee_id = body.user_id
    revision = db.get(Revision, entry.current_revision)
    notify(db, [body.user_id], f'你被分配审核「{revision.title}」', entry.id, user.id, team_id=team_id)
    audit(db, user, 'entry.assign', entry.id, team_id=team_id, user_id=body.user_id)
    return {'ok': True}


@app.post('/api/imports')
async def upload(request: Request, files: list[UploadFile] = File(...), name: str = Form(..., max_length=160), source: str = Form('', max_length=10000),
                 category: str = Form('common'), user=Depends(admin, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    if not name.strip() or len(files) > 200 or category not in ('common', 'streamer', 'style', 'translation'):
        raise HTTPException(422, '请填写批次名，最多上传 200 个文件，并选择有效分类')
    batch = Batch(team_id=team_id, name=name.strip(), source=source, author_id=user.id)
    db.add(batch)
    db.flush()
    total = 0
    for file in files:
        filename = file.filename or 'unknown'
        try:
            filename = compat.safe_path(filename)
        except ValueError as exc:
            raise HTTPException(422, str(exc)) from exc
        if not filename.lower().endswith(('.zip', '.md', '.jsonl')):
            raise HTTPException(422, '仅接受 ZIP、Markdown 和 JSONL 文件')
        raw = await file.read(compat.MAX_TOTAL + 1)
        total += len(raw)
        if total > compat.MAX_TOTAL:
            raise HTTPException(413, '单批上传总量不能超过 30 MB')
        if '/' not in filename and filename.lower().endswith('.md'):
            filename = category + '/' + filename
        db.add(Asset(batch_id=batch.id, filename=filename, data=raw, digest=compat.digest(raw)))
    db.add(Job(team_id=team_id, kind='import', target_id=batch.id))
    audit(db, user, 'import.upload', batch.id, team_id=team_id, files=len(files), bytes=total)
    return {'id': batch.id, 'status': 'queued'}


@app.get('/api/imports')
def batches(request: Request, page: int = Query(1, ge=1), user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    rows = db.scalars(select(Batch).where(Batch.team_id == team_id).order_by(Batch.created_at.desc()).offset((page - 1) * 30).limit(30)).all()
    return [{'id': b.id, 'name': b.name, 'source': b.source, 'status': b.status, 'created_at': b.created_at} for b in rows]


@app.get('/api/imports/{batch_id}')
def batch_detail(batch_id: str, request: Request, user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    batch = require_in_team(db, Batch, batch_id, team_id)
    items = db.scalars(select(ImportItem).where(ImportItem.batch_id == batch.id).order_by(ImportItem.path)).all()
    job = db.scalar(select(Job).where(Job.team_id == team_id, Job.target_id == batch.id).order_by(Job.created_at.desc()))
    return {'id': batch.id, 'name': batch.name, 'source': batch.source, 'status': batch.status, 'warnings': batch.warnings,
            'job': {'id': job.id, 'status': job.status, 'error': job.error} if job else None,
            'items': [{k: getattr(i, k) for k in ('id', 'path', 'classification', 'warnings', 'error', 'grouped', 'operation', 'base_revision')} for i in items],
            'assets': [{'id': a.id, 'filename': a.filename, 'digest': a.digest} for a in db.execute(select(Asset.id, Asset.filename, Asset.digest).where(Asset.batch_id == batch.id)).all()]}


@app.get('/api/import-items/{item_id}')
def preview_item(item_id: str, request: Request, user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    item = require(db, ImportItem, item_id)
    require_in_team(db, Batch, item.batch_id, team_id)
    old = db.get(Revision, item.base_revision) if item.base_revision else None
    return {'path': item.path, 'content': item.content, 'diff': list(difflib.unified_diff((old.content if old else '').splitlines(), item.content.splitlines(), fromfile='基础版本', tofile='导入版本', lineterm=''))}


@app.post('/api/imports/{batch_id}/confirm')
def confirm(batch_id: str, body: Selection, request: Request, user=Depends(admin, scope='function'), db=Depends(db_session, scope='function')):
    return confirm_batch(db, batch_id, body.item_ids, user, team_id=current_team_id(request), auto_approve=body.auto_approve)


@app.get('/api/assets/{asset_id}/download')
def original(asset_id: str, request: Request, user=Depends(admin, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    asset = require(db, Asset, asset_id)
    require_in_team(db, Batch, asset.batch_id, team_id)
    return Response(asset.data, media_type='application/octet-stream', headers={'Content-Disposition': f"attachment; filename*=UTF-8''{quote(asset.filename.split('/')[-1])}"})


@app.post('/api/jobs/{job_id}/retry')
def retry(job_id: str, request: Request, user=Depends(admin, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    workspace_lock(db, team_id)
    job = require_in_team(db, Job, job_id, team_id)
    if job.status != 'failed':
        raise HTTPException(409, '只能重试失败任务')
    if job.kind == 'release' and db.scalar(select(Release.id).where(Release.team_id == team_id, Release.status.in_(['queued', 'processing']))):
        raise HTTPException(409, '已有发布任务正在执行')
    job.status, job.error = 'queued', ''
    target = require_in_team(db, Batch if job.kind == 'import' else Release, job.target_id, team_id)
    target.status = 'queued'
    audit(db, user, 'job.retry', job.id, team_id=team_id)
    return {'ok': True}


@app.get('/api/releases')
def releases(request: Request, user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    ws = get_team(db, team_id)
    query = select(Release).where(Release.team_id == team_id).options(load_only(
        Release.id, Release.name, Release.notes, Release.status, Release.created_at,
        Release.snapshot, Release.report, Release.rollback_of, Release.profile, Release.parent_id))
    rows = db.scalars(query.order_by(Release.created_at.desc()).limit(100)).all()
    if ws.latest_release and all(r.id != ws.latest_release for r in rows):
        # Failed and pending jobs must not hide the last downloadable version.
        rows.extend(db.scalars(query.where(Release.id == ws.latest_release)))
    jobs = dict(db.execute(select(Job.target_id, Job.id).where(Job.team_id == team_id, Job.target_id.in_([r.id for r in rows]))).all())
    return [{'id': r.id, 'name': r.name, 'notes': r.notes, 'status': r.status, 'created_at': r.created_at,
             'profile': r.profile, 'parent_id': r.parent_id, 'count': len(r.snapshot), 'report': r.report, 'rollback_of': r.rollback_of, 'current': r.id == ws.latest_release,
             'job_id': jobs.get(r.id)} for r in rows]


@app.get('/api/releases/candidates')
def release_candidates(request: Request, user=Depends(admin, scope='function'), db=Depends(db_session, scope='function')):
    return publication_candidates(db, current_team_id(request))


@app.get('/api/releases/{release_id}/rollback-preview')
def rollback_preview(release_id: str, request: Request, user=Depends(admin, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    return rollback_plan(db, get_team(db, team_id), require_in_team(db, Release, release_id, team_id), show_content=True)


@app.post('/api/releases')
def release(body: ReleasePayload, request: Request, user=Depends(admin, scope='function'), db=Depends(db_session, scope='function')):
    result = prepare_release(db, user, body.name, body.notes, body.revision_ids, body.rollback_id, body.expected_parent, team_id=current_team_id(request))
    return {'id': result.id, 'status': result.status}


def verified_release_artifact(release: Release) -> bytes:
    artifact = release.artifact
    if not artifact or compat.digest(artifact) != release.report.get('sha256'):
        raise HTTPException(409, '发布包校验不一致，请联系管理员')
    return artifact


@app.get('/api/releases/{release_id}/package')
def team_package(release_id: str, request: Request, user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    release = require_in_team(db, Release, release_id, team_id)
    report = release.report
    if release.status != 'ready' or report.get('distribution') != 'independent-package':
        raise HTTPException(409, '仅可下载经原生校验的独立团队包')
    artifact = verified_release_artifact(release)
    audit(db, user, 'team.download', release.id, team_id=team_id)
    return Response(artifact, media_type='application/zip', headers={
        'Content-Disposition': f'attachment; filename="team-{release.id}.zip"'})


@app.get('/api/releases/{release_id}/nonoka-bundle')
def nonoka_bundle(release_id: str, request: Request, user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    ws = get_team(db, team_id)
    release = require_in_team(db, Release, release_id, team_id)
    report = release.report
    if release.status != 'ready' or not report.get('nonoka_ready'):
        raise HTTPException(409, '该版本未生成 Nonoka 预编译知识库包')
    if not release.nonoka_bundle or compat.digest(release.nonoka_bundle) != report.get('nonoka_bundle_sha256'):
        raise HTTPException(409, 'Nonoka 知识库包校验不一致，请联系管理员')
    audit(db, user, 'nonoka.download', release.id, team_id=team_id)
    return Response(release.nonoka_bundle, media_type='application/zip', headers={
        'Content-Disposition': f'attachment; filename="nonoka-{ws.slug}-{release.id[:8]}.zip"'})


@app.get('/api/releases/{release_id}/download')
def download(release_id: str, request: Request, archive: bool = False, user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    # Older reports call the compatibility ZIP "admin-export". Only the
    # separate audit archive includes review decisions, votes and sources.
    if archive and not can_manage_team(db, user, team_id):
        raise HTTPException(403, '仅管理员可下载审核归档')
    release = require_in_team(db, Release, release_id, team_id)
    if release.status != 'ready':
        raise HTTPException(409, '发布包尚未生成')
    content = release.archive if archive else verified_release_artifact(release)
    if not content:
        raise HTTPException(409, '审核归档不可用')
    audit(db, user, 'release.download', release.id, team_id=team_id, archive=archive)
    return Response(content, media_type='application/zip', headers={
        'Content-Disposition': f'attachment; filename="finesub-{release.id[:8]}{"-audit" if archive else ""}.zip"'})


@app.get('/api/notices')
def notices(request: Request, user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    rows = db.scalars(select(Notice).where(Notice.team_id == team_id, Notice.user_id == user.id).order_by(Notice.created_at.desc()).limit(60)).all()
    return [{k: getattr(r, k) for k in ('id', 'entry_id', 'text', 'read', 'created_at')} for r in rows]


@app.post('/api/notices/read')
def read_notices(request: Request, user=Depends(current_user, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    db.execute(update(Notice).where(Notice.team_id == team_id, Notice.user_id == user.id).values(read=True))
    return {'ok': True}


@app.get('/api/audit')
def audit_log(request: Request, page: int = Query(1, ge=1), user=Depends(admin, scope='function'), db=Depends(db_session, scope='function')):
    team_id = current_team_id(request)
    rows = db.scalars(select(Audit).where(Audit.team_id == team_id, Audit.action != 'auth.failure').order_by(Audit.created_at.desc()).offset((page - 1) * 50).limit(50)).all()
    actors = {row.actor_id for row in rows if row.actor_id}
    people = dict(db.execute(select(User.id, User.name).where(User.id.in_(actors))).all())
    return [{**{k: getattr(a, k) for k in ('id', 'action', 'target_id', 'detail', 'created_at')}, 'actor': people.get(a.actor_id, '系统')} for a in rows]


app.include_router(accounts.router)
app.include_router(memberships.router)
app.include_router(quick.router)
app.include_router(contributions.router)
app.include_router(materials.router)
app.include_router(merges.router)


@app.get('/api', include_in_schema=False)
@app.get('/api/{path:path}', include_in_schema=False)
def unknown_api():
    raise HTTPException(404, '接口不存在')

