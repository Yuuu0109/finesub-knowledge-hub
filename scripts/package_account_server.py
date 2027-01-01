"""Build a normal service update, or explicitly request the legacy test reset package."""
import argparse
import gzip
import hashlib
import io
import tarfile
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]
OUTPUT = ROOT / ".cache/server-update/finesub-review-server-update.tar.gz"
RESET_OUTPUT = ROOT / ".cache/account-only/finesub-review-server-reset.tar.gz"


def read(path):
    if path.is_symlink() or not path.is_file():
        raise ValueError(f"Expected regular file: {path}")
    return path.read_bytes().replace(b"\r\n", b"\n")


def contents(*, reset=False):
    payload = {
        name: read(ROOT / name) for name in (
            ".dockerignore", "Dockerfile", "backend/requirements.lock", "backend/requirements-native.txt",
        )
    }
    for path in sorted((ROOT / "backend/app").iterdir()):
        if path.suffix in {".py", ".json"}:
            payload[path.relative_to(ROOT).as_posix()] = read(path)
    if not {"backend/app/main.py", "backend/app/db.py", "backend/app/worker.py"} <= payload.keys():
        raise ValueError("Incomplete backend")
    helper = "reset_database.py" if reset else "migrate_accounts.py"
    payload[helper] = read(ROOT / "deploy" / helper)
    payload["SHA256SUMS"] = "".join(
        f"{hashlib.sha256(data).hexdigest()}  {name}\n" for name, data in payload.items()
    ).encode()
    return {
        "update-server.sh": read(ROOT / "deploy/update-server.sh"),
        **{f"account-update/{name}": data for name, data in payload.items()},
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--reset-package", action="store_true", help="Only for disposable legacy test databases")
    args = parser.parse_args()
    files = contents(reset=args.reset_package)
    output = RESET_OUTPUT if args.reset_package else OUTPUT
    output.parent.mkdir(parents=True, exist_ok=True)
    with output.open("wb") as dest, gzip.GzipFile(fileobj=dest, mode="wb", filename="", mtime=0) as zipped:
        with tarfile.open(fileobj=zipped, mode="w", format=tarfile.USTAR_FORMAT) as archive:
            for name, data in files.items():
                header = tarfile.TarInfo(name)
                header.mode = 0o755 if name == "update-server.sh" else 0o644
                header.size = len(data)
                archive.addfile(header, io.BytesIO(data))
    with tarfile.open(output) as archive:
        if archive.getnames() != list(files):
            raise ValueError("Unexpected file list")
        for name, data in files.items():
            if archive.extractfile(name).read() != data:
                raise ValueError(f"Archive mismatch: {name}")
    print(f"{hashlib.sha256(output.read_bytes()).hexdigest()}  {output}")


if __name__ == "__main__":
    main()
