"""Team-scoped member administration and single-display invitation codes."""
import secrets
import time

from fastapi import APIRouter, Depends, HTTPException, Request
from pydantic import BaseModel, ConfigDict, Field
from sqlalchemy import and_, delete, func, or_, select, update

from . import security
from .db import AccessSession, AccountSession, Team, TeamAdmin, TeamInvite, TeamMember, User, now
from .security import admin, can_manage_team, current_team_id, db_session, token_hash
from .services import audit, require_in_team, workspace_lock


router = APIRouter(prefix='/api/team')
manager = Depends(admin, scope='function')
session = Depends(db_session, scope='function')


class MemberChange(BaseModel):
    model_config = ConfigDict(extra='forbid', strict=True)
    active: bool


class NewInvite(BaseModel):
    model_config = ConfigDict(extra='forbid', strict=True)
    max_uses: int | None = Field(default=None, ge=1, le=1_000_000)
    days: int | None = Field(default=None, ge=1, le=36_500)


def _manager_lock(db, request, actor):
    team = workspace_lock(db, current_team_id(request))
    db.refresh(actor)
    if not team.active or not can_manage_team(db, actor, team.id):
        raise HTTPException(403, '当前团队管理权限已变更')
    return team.id


def _membership(db, team_id, user_id):
    return db.scalar(select(TeamMember).where(
        TeamMember.team_id == team_id, TeamMember.user_id == user_id).execution_options(populate_existing=True))


def _eligible_member(db, team, user_id):
    if not team.active or not db.scalar(select(User.active).where(User.id == user_id)):
        raise HTTPException(403, '账号或团队不可用')
    member = _membership(db, team.id, user_id)
    if member and not member.active:
        raise HTTPException(403, '你在该团队的成员资格已停用，请联系团队管理员')
    return member


def ensure_member(db, team_id, user_id) -> TeamMember:
    """Grant an initial membership, never reactivate a disabled membership."""
    return ensure_member_in_locked_team(db, workspace_lock(db, team_id), user_id)


def ensure_member_in_locked_team(db, team: Team, user_id) -> TeamMember:
    """The caller holds workspace_lock while checking this team's access policy."""
    member = _eligible_member(db, team, user_id)
    if not member:
        member = TeamMember(team_id=team.id, user_id=user_id)
        db.add(member)
        db.flush()
    return member


def _status(invite, timestamp):
    if invite.revoked_at is not None:
        return 'revoked'
    if invite.expires_at is not None and invite.expires_at <= timestamp:
        return 'expired'
    if invite.max_uses is not None and invite.uses >= invite.max_uses:
        return 'exhausted'
    return 'active'


def redeem_invite(db, user, code) -> Team:
    """Join within the caller's transaction, including when registering an account."""
    if not user.active or not user.password:
        raise HTTPException(403, '请使用已启用的个人账号加入团队')
    digest = token_hash(code.strip())
    # Obtain only the lock key before waiting. Re-read the code, quota and
    # membership under the team lock used by revocations and member changes.
    team_id = db.scalar(select(TeamInvite.team_id).where(TeamInvite.code_hash == digest))
    if not team_id:
        raise HTTPException(422, '邀请码无效或已失效')
    team = workspace_lock(db, team_id)
    invite = db.scalar(select(TeamInvite).where(
        TeamInvite.team_id == team.id, TeamInvite.code_hash == digest).execution_options(populate_existing=True))
    status = _status(invite, int(time.time())) if invite else None
    if not team.active or status not in ('active', 'exhausted'):
        raise HTTPException(422, '邀请码无效或已失效')
    existing = _eligible_member(db, team, user.id)
    if status == 'exhausted' and not (existing and existing.invite_id == invite.id):
        raise HTTPException(409, '邀请码使用次数已达上限')
    if existing or security.has_team_grant(db, user, team.id):
        return team
    db.add(TeamMember(team_id=team.id, user_id=user.id, invite_id=invite.id))
    invite.uses += 1
    audit(db, user, 'invite.redeem', invite.id, team_id=team.id)
    db.flush()
    return team


def _member_rows(team_id):
    # An administrator may have a grant without an ordinary membership.
    return (select(User, TeamMember, TeamAdmin).select_from(User)
            .outerjoin(TeamMember, and_(TeamMember.user_id == User.id, TeamMember.team_id == team_id))
            .outerjoin(TeamAdmin, and_(TeamAdmin.user_id == User.id, TeamAdmin.team_id == team_id))
            .where(or_(TeamMember.id.is_not(None), TeamAdmin.id.is_not(None))))


def _member_view(user, member, grant):
    return {'id': user.id, 'username': user.username, 'name': user.name, 'is_super_admin': user.is_super_admin,
            'passcode_member': not bool(user.password), 'role': 'admin' if grant or user.is_super_admin else 'member',
            'account_active': user.active, 'has_membership': member is not None,
            'active': user.active and (member is None or member.active),
            'joined_at': member.joined_at if member else grant.created_at,
            'invite_id': member.invite_id if member else None}


@router.get('/members')
def members(request: Request, actor=manager, db=session):
    query = _member_rows(current_team_id(request)).order_by(
        func.coalesce(TeamMember.joined_at, TeamAdmin.created_at).desc(), User.id)
    return [_member_view(*row) for row in db.execute(query)]


@router.patch('/members/{user_id}')
def change_member(user_id: str, body: MemberChange, request: Request, actor=manager, db=session):
    team_id = _manager_lock(db, request, actor)
    if user_id == actor.id:
        raise HTTPException(403, '不能修改自己的成员资格')
    record = db.execute(_member_rows(team_id).where(User.id == user_id)).one_or_none()
    if not record:
        raise HTTPException(404, '团队成员不存在')
    user, member, grant = record
    if grant or not member or user.is_super_admin or security.has_team_grant(db, user, team_id):
        raise HTTPException(403, '不能在成员管理中停用或恢复管理员')
    if not user.active:
        raise HTTPException(409, '该账号已全局停用，请联系超级管理员')
    member.active = body.active
    if not member.active:
        db.execute(delete(AccessSession).where(AccessSession.team_id == team_id, AccessSession.user_id == user_id))
        db.execute(update(AccountSession).where(
            AccountSession.team_id == team_id, AccountSession.user_id == user_id).values(team_id=None))
    audit(db, actor, 'member.update', user_id, team_id=team_id, active=member.active)
    return _member_view(user, member, grant)


def _invite_view(invite, timestamp):
    return {'id': invite.id, 'hint': invite.hint, 'uses': invite.uses, 'max_uses': invite.max_uses,
            'expires_at': invite.expires_at, 'created_at': invite.created_at, 'revoked_at': invite.revoked_at,
            'created_by': invite.created_by, 'status': _status(invite, timestamp), 'members': []}


def _invite_rows(db, team_id, invite_id=None):
    query = (select(TeamInvite, User.id, User.name).select_from(TeamInvite)
             .outerjoin(TeamMember, and_(TeamMember.invite_id == TeamInvite.id, TeamMember.team_id == team_id))
             .outerjoin(User, User.id == TeamMember.user_id)
             .where(TeamInvite.team_id == team_id)
             .order_by(TeamInvite.created_at.desc(), TeamInvite.id, TeamMember.joined_at, User.id))
    if invite_id is not None:
        query = query.where(TeamInvite.id == invite_id)
    timestamp = int(time.time())
    result = {}
    for invite, user_id, name in db.execute(query):
        if invite.id not in result:
            result[invite.id] = _invite_view(invite, timestamp)
        if user_id:
            result[invite.id]['members'].append({'id': user_id, 'name': name})
    return list(result.values())


@router.get('/invites')
def invites(request: Request, actor=manager, db=session):
    return _invite_rows(db, current_team_id(request))


@router.post('/invites')
def create_invite(body: NewInvite, request: Request, actor=manager, db=session):
    team_id = _manager_lock(db, request, actor)
    timestamp = int(time.time())
    code = secrets.token_urlsafe(24)
    invite = TeamInvite(team_id=team_id, code_hash=token_hash(code), hint=code[-4:], created_by=actor.id,
                        max_uses=body.max_uses, expires_at=timestamp + body.days * 86400 if body.days else None)
    db.add(invite)
    db.flush()
    audit(db, actor, 'invite.create', invite.id, team_id=team_id,
          max_uses=invite.max_uses, expires_at=invite.expires_at)
    return {**_invite_view(invite, timestamp), 'code': code}


@router.post('/invites/{invite_id}/revoke')
def revoke_invite(invite_id: str, request: Request, actor=manager, db=session):
    team_id = _manager_lock(db, request, actor)
    invite = require_in_team(db, TeamInvite, invite_id, team_id)
    if invite.revoked_at is None:
        invite.revoked_at = now()
        audit(db, actor, 'invite.revoke', invite.id, team_id=team_id)
    return _invite_rows(db, team_id, invite.id)[0]
