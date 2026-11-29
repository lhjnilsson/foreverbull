"""The import sentence is filled from the file, not from the traceback."""

from pathlib import Path

from framework.cli_run import describe_import
from framework.messages import algorithm_import_sentence
from steps.backtest import run_fails_because_the_algorithm_could_not_be_loaded


def test_describe_import_names_the_line_and_the_exception(tmp_path: Path):
    path = tmp_path / "broken_algorithm.py"
    path.write_text("import not_a_real_module_bdd\n", encoding="utf-8")
    line, exception_type, message = describe_import(path)
    assert line == 1
    assert exception_type == "ModuleNotFoundError"
    assert message == "No module named 'not_a_real_module_bdd'"


def test_import_sentence_uses_the_typed_command():
    sentence = algorithm_import_sentence(
        "/tmp/broken_algorithm.py",
        1,
        "ModuleNotFoundError",
        "No module named 'not_a_real_module_bdd'",
        "fbull backtest run demo /tmp/broken_algorithm.py",
    )
    assert sentence == (
        "Couldn't load the algorithm in /tmp/broken_algorithm.py: line 1 raised "
        "ModuleNotFoundError: No module named 'not_a_real_module_bdd'. "
        "Fix that line, then run `fbull backtest run demo /tmp/broken_algorithm.py` again."
    )


def test_import_then_compares_stderr_and_ignores_progress(capsys):
    sentence = algorithm_import_sentence(
        "/tmp/broken_algorithm.py",
        1,
        "ModuleNotFoundError",
        "No module named 'not_a_real_module_bdd'",
        "fbull backtest run demo /tmp/broken_algorithm.py",
    )
    run_fails_because_the_algorithm_could_not_be_loaded(
        {"exit_code": 1, "stdout": "- Creating\n", "stderr": sentence + "\n", "sentence": sentence}
    )
    assert capsys.readouterr().out == ""
