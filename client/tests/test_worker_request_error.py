from foreverbull import worker
from foreverbull.models.finance import WORKER_MARKET_DATA_DENIED
from foreverbull.models.finance import market_data_denied_line
from foreverbull.models.finance import present_market_data_failure
from foreverbull.models.finance import worker_request_error
from foreverbull.models.finance import worker_request_failure


class _DatabaseError(Exception):
    def __init__(self, message: str, *, sqlstate: str = "", pgcode: str = ""):
        super().__init__(message)
        self.sqlstate = sqlstate
        self.pgcode = pgcode


class _Wrapped(Exception):
    def __init__(self, message: str, orig: BaseException):
        super().__init__(message)
        self.orig = orig


def test_permission_denied_is_one_sentence_without_the_statement():
    statement = "SELECT symbol FROM asset_symbol WHERE symbol IN ('AAPL')"
    orig = _DatabaseError("permission denied for table asset_symbol", sqlstate="42501")
    err = _Wrapped(statement, orig)
    text = worker_request_error(err)
    assert text == WORKER_MARKET_DATA_DENIED
    assert text == market_data_denied_line(None)
    assert "SELECT" not in text
    assert "asset_symbol" not in text
    assert "SQLAlchemy" not in text
    assert "permission denied for table" not in text
    assert "worker" not in text.lower()
    assert "database" not in text.lower()
    assert "table" not in text.lower()


def test_pgcode_permission_denied_uses_the_same_sentence():
    orig = _DatabaseError("permission denied for table asset_symbol", pgcode="42501")
    err = _Wrapped("SELECT 1 FROM asset_symbol", orig)
    assert worker_request_error(err) == WORKER_MARKET_DATA_DENIED


def test_other_errors_keep_their_text():
    err = ValueError("cash reserve outside [0, 1)")
    assert worker_request_error(err) == repr(err)


def test_a_strategy_error_reports_its_type_separately():
    err = ValueError("cash reserve outside [0, 1)")
    message, exception_type = worker_request_failure(err)
    assert exception_type == "ValueError"
    assert message == repr(err)
    assert "cash reserve" not in exception_type


def test_permission_denied_reports_no_exception_type():
    orig = _DatabaseError("permission denied for table asset_symbol", sqlstate="42501")
    message, exception_type = worker_request_failure(_Wrapped("SELECT 1 FROM asset_symbol", orig))
    assert message == WORKER_MARKET_DATA_DENIED
    assert exception_type == ""


def test_worker_failure_response_names_the_exception_type():
    response = worker.failure_response(ValueError("cash reserve outside [0, 1)"))
    assert response.exception_type == "ValueError"
    assert response.error == "ValueError('cash reserve outside [0, 1)')"
    assert "cash reserve" not in response.exception_type


def test_exception_type_longer_than_64_characters_is_capped():
    long_name = "E" + ("r" * 80)
    long_error = type(long_name, (Exception,), {})
    _message, exception_type = worker_request_failure(long_error("boom"))
    assert exception_type == long_name[:64]
    assert len(exception_type) == 64
    assert long_name not in exception_type

    response = worker.failure_response(long_error("boom"))
    assert response.exception_type == long_name[:64]
    assert len(response.exception_type) == 64

    exact = "E" + ("x" * 63)
    exact_error = type(exact, (Exception,), {})
    _message, exception_type = worker_request_failure(exact_error("boom"))
    assert exception_type == exact
    assert len(exception_type) == 64


def test_exception_type_cap_counts_characters_not_bytes():
    # Ä is one character and two UTF-8 bytes. A byte cap would split it.
    name = "Ä" * 65
    err = type(name, (Exception,), {})("boom")
    _message, exception_type = worker_request_failure(err)
    assert exception_type == "Ä" * 64
    assert len(exception_type) == 64
    assert len(exception_type.encode()) == 128

    response = worker.failure_response(err)
    assert response.exception_type == "Ä" * 64


def test_worker_failure_response_leaves_the_type_unset_for_market_data():
    orig = _DatabaseError("permission denied for table asset_symbol", sqlstate="42501")
    response = worker.failure_response(_Wrapped("SELECT 1 FROM asset_symbol", orig))
    assert response.error == WORKER_MARKET_DATA_DENIED
    assert response.has_field("exception_type") is False
    assert "SELECT" not in (response.error or "")


def test_the_printed_line_names_the_backtest_when_the_command_has_one():
    named = "Couldn't run backtest 'spy': the data service can't read market data. This is a bug in the Foreverbull install, not in your strategy."
    assert market_data_denied_line("spy") == named
    assert market_data_denied_line("  spy  ") == named
    assert market_data_denied_line("") == WORKER_MARKET_DATA_DENIED
    assert market_data_denied_line("   ") == WORKER_MARKET_DATA_DENIED
    wrapped = "run execution: rpc error: code = FailedPrecondition desc = " + WORKER_MARKET_DATA_DENIED
    assert present_market_data_failure(wrapped, "spy") == named
    assert present_market_data_failure("some other failure", "spy") == "some other failure"
