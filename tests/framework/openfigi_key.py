"""Place the optional OpenFIGI key where fbenv create reads it."""

import os
import subprocess

from pathlib import Path


_REPO = Path(__file__).resolve().parents[2]
_SCRIPT = _REPO / ".github" / "scripts" / "place_openfigi_key.sh"


def place_openfigi_key(destination: Path) -> None:
    """Write destination from OPENFIGI_API_KEY, or leave the path absent.

    The key stays in the environment and is not printed. A non-empty key
    is written to a new mode 0600 file and renamed into place. An empty
    key removes a stale file. A symlink is refused.
    """
    env = os.environ.copy()
    env["OPENFIGI_KEY_FILE"] = str(destination)
    completed = subprocess.run(
        ["bash", str(_SCRIPT)],
        env=env,
        check=False,
        capture_output=True,
        text=True,
    )
    if completed.stdout:
        print(completed.stdout, end="")
    if completed.returncode != 0:
        detail = completed.stderr.strip()
        raise RuntimeError(detail or "could not place the OpenFIGI key")
    _refuse_bad_key_file(destination)


def _refuse_bad_key_file(destination: Path) -> None:
    if destination.is_symlink():
        raise RuntimeError("OpenFIGI key file is a symlink")
    key = os.environ.get("OPENFIGI_API_KEY", "")
    if key.strip() == "":
        if destination.exists():
            raise RuntimeError("OpenFIGI key file is still present")
        return
    if not destination.is_file():
        raise RuntimeError("OpenFIGI key was set but the file was not written")
    info = destination.lstat()
    if info.st_size == 0:
        destination.unlink()
        raise RuntimeError("OpenFIGI key file is empty")
    if info.st_mode & 0o077:
        destination.unlink()
        raise RuntimeError("OpenFIGI key file is readable by group or others")
