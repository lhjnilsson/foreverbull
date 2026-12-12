import subprocess

from pathlib import Path

import pytest

from foreverbull_cli.env.environment import OpenFIGIKeyFileError

from cli.tests.env.test_environment import FakeRunner
from cli.tests.env.test_environment import _assert_secret_not_shown
from cli.tests.env.test_environment import _completed
from cli.tests.env.test_environment import _manager


def _values(stdout: str) -> subprocess.CompletedProcess[str]:
    return _completed(stdout=stdout)


def _key_file(manager, text: str = "secret\n", mode: int = 0o600) -> Path:
    path = manager.environment.path / "openfigi-api-key"
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text)
    path.chmod(mode)
    return path


_UNREADABLE = (
    "fbenv didn't apply the OpenFIGI key because helm returned settings fbenv couldn't read. "
    "Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
)


def test_openfigi_key_is_patched_onto_the_credentials_secret(tmp_path: Path, capsys: pytest.CaptureFixture[str]):
    secret = "figi-test-key-not-for-logs"
    runner = FakeRunner()
    runner.on(["helm", "get", "values"], _values("{}"))
    manager = _manager(tmp_path, runner)
    manager.openfigi_command = "fbenv create"
    key_path = manager.environment.path / "openfigi-api-key"
    key_path.parent.mkdir(parents=True, exist_ok=True)
    key_path.write_text(secret + "\n")
    key_path.chmod(0o600)
    manager._apply_openfigi_key()
    patches = [call for call in runner.calls if "patch" in call and "foreverbull-credentials" in call]
    assert len(patches) == 1
    assert any(arg.startswith("--patch-file=") for arg in patches[0])
    restarts = [
        call for call in runner.calls if "rollout" in call and "restart" in call and "deployment/foreverbull" in call
    ]
    assert len(restarts) == 1
    _assert_secret_not_shown(runner, secret, capsys)


def test_openfigi_key_uses_credentials_existing_secret(tmp_path: Path):
    runner = FakeRunner()
    runner.on(
        ["helm", "get", "values"],
        _values('{"credentials":{"existingSecret":"platform-credentials"}}'),
    )
    manager = _manager(tmp_path, runner)
    manager.openfigi_command = "fbenv update"
    key_path = manager.environment.path / "openfigi-api-key"
    key_path.parent.mkdir(parents=True, exist_ok=True)
    key_path.write_text("another-key\n")
    key_path.chmod(0o600)
    manager._apply_openfigi_key()
    patches = [call for call in runner.calls if "patch" in call]
    assert len(patches) == 1
    assert "platform-credentials" in patches[0]
    assert "foreverbull-credentials" not in patches[0]


def test_missing_openfigi_key_file_does_not_patch(tmp_path: Path):
    runner = FakeRunner()
    manager = _manager(tmp_path, runner)
    manager._apply_openfigi_key()
    assert runner.calls == []


def test_empty_openfigi_key_is_one_line(tmp_path: Path):
    runner = FakeRunner()
    manager = _manager(tmp_path, runner)
    manager.openfigi_command = "fbenv create --start"
    key_path = manager.environment.path / "openfigi-api-key"
    key_path.parent.mkdir(parents=True, exist_ok=True)
    key_path.write_text("\n")
    key_path.chmod(0o600)
    with pytest.raises(OpenFIGIKeyFileError) as caught:
        manager._apply_openfigi_key()
    assert str(caught.value) == (
        f"fbenv didn't apply the OpenFIGI key because {key_path} is empty. "
        "Put the key in that file, or delete the file to use OpenFIGI without a key, "
        "then run `fbenv create --start` again with the same options."
    )
    assert runner.calls == []


def test_world_readable_openfigi_key_names_chmod(tmp_path: Path):
    runner = FakeRunner()
    manager = _manager(tmp_path, runner)
    manager.openfigi_command = "fbenv update"
    key_path = manager.environment.path / "openfigi-api-key"
    key_path.parent.mkdir(parents=True, exist_ok=True)
    key_path.write_text("secret\n")
    key_path.chmod(0o644)
    with pytest.raises(OpenFIGIKeyFileError) as caught:
        manager._apply_openfigi_key()
    assert str(caught.value) == (
        f"fbenv didn't apply the OpenFIGI key because {key_path} is readable by other users. "
        f"Run `chmod 600 {key_path}`, then run `fbenv update` again with the same options."
    )
    assert runner.calls == []


def test_empty_helm_values_fail(tmp_path: Path):
    runner = FakeRunner()
    runner.on(["helm", "get", "values"], _values(""))
    manager = _manager(tmp_path, runner)
    manager.openfigi_command = "fbenv create"
    key_path = manager.environment.path / "openfigi-api-key"
    key_path.parent.mkdir(parents=True, exist_ok=True)
    key_path.write_text("secret\n")
    key_path.chmod(0o600)
    with pytest.raises(OpenFIGIKeyFileError) as caught:
        manager._apply_openfigi_key()
    assert str(caught.value) == _UNREADABLE


def test_patch_failure_names_the_typed_command(tmp_path: Path):
    runner = FakeRunner()
    runner.on(["helm", "get", "values"], _values("{}"))
    runner.on(["kubectl"], _completed(returncode=1), contains="patch")
    manager = _manager(tmp_path, runner)
    manager.openfigi_command = "fbenv create --cluster local"
    _key_file(manager)
    with pytest.raises(OpenFIGIKeyFileError) as caught:
        manager._apply_openfigi_key()
    assert str(caught.value) == (
        "fbenv didn't apply the OpenFIGI key because it couldn't save the key to the environment's "
        "credentials. Run `fbenv create --cluster local` again with the same options."
    )


def test_restart_failure_says_the_key_was_saved(tmp_path: Path):
    runner = FakeRunner()
    runner.on(["helm", "get", "values"], _values("{}"))
    runner.on(["kubectl"], _completed(returncode=1), contains="restart")
    manager = _manager(tmp_path, runner)
    manager.openfigi_command = "fbenv update"
    _key_file(manager)
    with pytest.raises(OpenFIGIKeyFileError) as caught:
        manager._apply_openfigi_key()
    assert str(caught.value) == (
        "fbenv saved the OpenFIGI key but couldn't restart foreverbull, so foreverbull still runs "
        "without the new key. Run `fbenv update` again with the same options."
    )


def test_helm_get_values_failure_names_the_typed_command(tmp_path: Path):
    runner = FakeRunner()
    runner.on(["helm", "get", "values"], _completed(returncode=1, stderr="connection refused"))
    manager = _manager(tmp_path, runner)
    manager.openfigi_command = "fbenv update --namespace foreverbull"
    _key_file(manager)
    with pytest.raises(OpenFIGIKeyFileError) as caught:
        manager._apply_openfigi_key()
    assert str(caught.value) == (
        "fbenv didn't apply the OpenFIGI key because it couldn't read the environment's settings from helm. "
        "Run `fbenv update --namespace foreverbull` again with the same options."
    )


def test_helm_values_that_are_not_json_are_reported(tmp_path: Path):
    runner = FakeRunner()
    runner.on(["helm", "get", "values"], _values("not-json"))
    manager = _manager(tmp_path, runner)
    manager.openfigi_command = "fbenv create"
    _key_file(manager)
    with pytest.raises(OpenFIGIKeyFileError) as caught:
        manager._apply_openfigi_key()
    assert str(caught.value) == _UNREADABLE


def test_existing_secret_name_must_match_the_chart(tmp_path: Path):
    runner = FakeRunner()
    runner.on(["helm", "get", "values"], _values('{"credentials":{"existingSecret":"Bad_Name"}}'))
    manager = _manager(tmp_path, runner)
    manager.openfigi_command = "fbenv create"
    _key_file(manager)
    with pytest.raises(OpenFIGIKeyFileError) as caught:
        manager._apply_openfigi_key()
    assert str(caught.value) == _UNREADABLE
    assert not any("patch" in call for call in runner.calls)


def test_helm_values_with_a_bad_shape_are_reported(tmp_path: Path):
    runner = FakeRunner()
    runner.on(["helm", "get", "values"], _values('{"credentials":"platform-credentials"}'))
    manager = _manager(tmp_path, runner)
    manager.openfigi_command = "fbenv create"
    _key_file(manager)
    with pytest.raises(OpenFIGIKeyFileError) as caught:
        manager._apply_openfigi_key()
    assert str(caught.value) == _UNREADABLE


def test_unset_command_uses_fbenv_update_when_the_release_exists(tmp_path: Path):
    runner = FakeRunner()
    manager = _manager(tmp_path, runner)
    path = _key_file(manager, text="\n")
    with pytest.raises(OpenFIGIKeyFileError) as caught:
        manager._apply_openfigi_key()
    assert str(caught.value) == (
        f"fbenv didn't apply the OpenFIGI key because {path} is empty. "
        "Put the key in that file, or delete the file to use OpenFIGI without a key, "
        "then run `fbenv update` again with the same options."
    )


def test_unset_command_uses_fbenv_create_only_when_helm_says_the_release_is_absent(tmp_path: Path):
    runner = FakeRunner()
    runner.on(["helm", "status"], _completed(returncode=1, stderr="Error: release: not found"))
    manager = _manager(tmp_path, runner)
    path = _key_file(manager, text="\n")
    with pytest.raises(OpenFIGIKeyFileError) as caught:
        manager._apply_openfigi_key()
    assert str(caught.value) == (
        f"fbenv didn't apply the OpenFIGI key because {path} is empty. "
        "Put the key in that file, or delete the file to use OpenFIGI without a key, "
        "then run `fbenv create` again with the same options."
    )
