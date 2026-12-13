"""The e2e key file is mode 0600, or absent. No cluster."""

import os
import subprocess

from pathlib import Path

import pytest

from framework.openfigi_key import place_openfigi_key


_KEY = "figi-test-key $(not-run) $HOME"


def test_nonempty_key_is_written_mode_600_and_not_printed(tmp_path: Path, monkeypatch, capsys):
    monkeypatch.setenv("OPENFIGI_API_KEY", _KEY)
    dest = tmp_path / "env" / "openfigi-api-key"
    place_openfigi_key(dest)
    assert dest.read_text(encoding="utf-8") == _KEY + "\n"
    assert dest.stat().st_mode & 0o777 == 0o600
    captured = capsys.readouterr()
    assert captured.out == "OpenFIGI key: set\n"
    assert _KEY not in captured.out
    assert _KEY not in captured.err


def test_parent_umask_does_not_widen_the_file(tmp_path: Path, monkeypatch):
    monkeypatch.setenv("OPENFIGI_API_KEY", _KEY)
    dest = tmp_path / "openfigi-api-key"
    previous = os.umask(0)
    try:
        place_openfigi_key(dest)
    finally:
        os.umask(previous)
    assert dest.stat().st_mode & 0o777 == 0o600


def test_log_only_does_not_create_a_file(tmp_path: Path):
    script = Path(__file__).resolve().parents[2] / ".github" / "scripts" / "place_openfigi_key.sh"
    env = os.environ.copy()
    env["OPENFIGI_API_KEY"] = _KEY
    env["OPENFIGI_KEY_FILE"] = ""
    completed = subprocess.run(
        ["bash", str(script)],
        cwd=tmp_path,
        env=env,
        capture_output=True,
        text=True,
        check=False,
    )
    assert completed.returncode == 0
    assert completed.stdout == "OpenFIGI key: set\n"
    assert _KEY not in completed.stdout
    assert _KEY not in completed.stderr
    assert list(tmp_path.iterdir()) == []


def test_existing_world_readable_file_is_replaced_with_mode_600(tmp_path: Path, monkeypatch):
    monkeypatch.setenv("OPENFIGI_API_KEY", _KEY)
    dest = tmp_path / "openfigi-api-key"
    dest.write_text("old\n", encoding="utf-8")
    dest.chmod(0o644)
    old_inode = dest.stat().st_ino
    place_openfigi_key(dest)
    assert dest.read_text(encoding="utf-8") == _KEY + "\n"
    assert dest.stat().st_mode & 0o777 == 0o600
    assert not dest.is_symlink()
    assert dest.stat().st_ino != old_inode


def test_empty_key_refuses_a_symlink(tmp_path: Path, monkeypatch):
    monkeypatch.setenv("OPENFIGI_API_KEY", "")
    target = tmp_path / "elsewhere"
    target.write_text("kept\n", encoding="utf-8")
    dest = tmp_path / "openfigi-api-key"
    dest.symlink_to(target)
    with pytest.raises(RuntimeError, match="symlink"):
        place_openfigi_key(dest)
    assert dest.is_symlink()
    assert target.read_text(encoding="utf-8") == "kept\n"


def test_symlink_destination_is_refused(tmp_path: Path, monkeypatch):
    monkeypatch.setenv("OPENFIGI_API_KEY", _KEY)
    target = tmp_path / "elsewhere"
    target.write_text("kept\n", encoding="utf-8")
    dest = tmp_path / "openfigi-api-key"
    dest.symlink_to(target)
    with pytest.raises(RuntimeError, match="symlink"):
        place_openfigi_key(dest)
    assert dest.is_symlink()
    assert target.read_text(encoding="utf-8") == "kept\n"
    assert _KEY not in target.read_text(encoding="utf-8")


@pytest.mark.parametrize("value", ["", " \n\t", None])
def test_empty_key_does_not_create_the_file(tmp_path: Path, monkeypatch, capsys, value: str | None):
    if value is None:
        monkeypatch.delenv("OPENFIGI_API_KEY", raising=False)
    else:
        monkeypatch.setenv("OPENFIGI_API_KEY", value)
    dest = tmp_path / "openfigi-api-key"
    place_openfigi_key(dest)
    assert not dest.exists()
    captured = capsys.readouterr()
    assert captured.out == "OpenFIGI key: not set\n"
    assert captured.err == ""


@pytest.mark.parametrize("value", ["", " \n\t"])
def test_empty_key_removes_a_stale_file(tmp_path: Path, monkeypatch, capsys, value: str):
    monkeypatch.setenv("OPENFIGI_API_KEY", value)
    dest = tmp_path / "openfigi-api-key"
    dest.write_text("already-there\n", encoding="utf-8")
    dest.chmod(0o644)
    place_openfigi_key(dest)
    assert not dest.exists()
    assert not dest.is_symlink()
    captured = capsys.readouterr()
    assert captured.out == "OpenFIGI key: not set\n"
    assert "already-there" not in captured.out
    assert "already-there" not in captured.err
