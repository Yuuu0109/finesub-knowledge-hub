"""Regression checks for read-only detection of historical deployment schemas."""
from pathlib import Path
import runpy

import pytest

from app import db, share_receipts, structured_push  # register all current tables


ROOT = Path(__file__).resolve().parents[2]
classify = runpy.run_path(str(ROOT / "deploy/migrate_accounts.py"))["classify"]


def schema(version):
    tables = {table.name: set(table.columns.keys()) for table in db.Base.metadata.tables.values()}
    if version == "current":
        return tables
    tables["access_gate"] = {"id", "passphrase_hash"}
    tables["access_sessions"] = {"id", "user_id", "team_id", "csrf", "expires"}
    tables["teams"].add("passphrase_hash")
    tables["users"].add("review_as_id")
    if version == "mixed":
        tables["teams"].add("legacy_access")
        tables["users"].add("review_as_team_id")
    if version == "legacy":
        for table in ("account_sessions", "team_members", "team_invites"):
            del tables[table]
        tables["login_sessions"].difference_update({"access_id", "team_id"})
    return tables


@pytest.mark.parametrize("version,expected", [
    ("legacy", "legacy"), ("mixed", "mixed"), ("prepared", "mixed"), ("current", "current"),
])
def test_identifies_deployment_and_retries_after_prepare(version, expected):
    assert classify(schema(version)) == expected


@pytest.mark.parametrize("table,column", [
    ("team_members", None), ("team_invites", "code_hash"), ("login_sessions", "access_id"),
    ("access_gate", None), ("access_sessions", "team_id"), ("teams", "legacy_access"),
    ("teams", "passphrase_hash"), ("users", "is_super_admin"), ("users", "review_as_id"),
])
def test_partial_or_unknown_schema_is_refused(table, column):
    tables = schema("mixed")
    if column:
        tables[table].remove(column)
    else:
        del tables[table]
    with pytest.raises(SystemExit):
        classify(tables)


def test_custom_gate_data_is_never_selected_for_automatic_drop():
    tables = schema("mixed")
    tables["access_gate"].add("custom")
    with pytest.raises(SystemExit, match="access_gate"):
        classify(tables)


def test_regular_and_reset_packages_have_separate_database_helpers():
    package = runpy.run_path(str(ROOT / "scripts/package_account_server.py"))["contents"]
    for reset in (False, True):
        files = package(reset=reset)
        helper = "reset_database.py" if reset else "migrate_accounts.py"
        assert {p for p in files if p.endswith(".py") and "/backend/" not in p} == {"account-update/" + helper}
        assert f"  {helper}\n" in files["account-update/SHA256SUMS"].decode()
