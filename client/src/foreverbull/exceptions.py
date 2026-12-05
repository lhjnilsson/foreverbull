class ConnectionError(Exception):
    def __init__(self, *args: object, cause: str | None = None):
        super().__init__(*args)
        # The redacted "Type: message" of the error that caused this one.
        self.cause = cause


class DatabaseError(Exception):
    """The database could not be opened for a reason other than the connection."""

    def __init__(self, *args: object, cause: str | None = None):
        super().__init__(*args)
        self.cause = cause


class DatabaseDriverError(DatabaseError):
    """The Python driver for the database URL is not installed. The database is not at fault."""

    def __init__(self, *args: object, driver: str, cause: str | None = None):
        super().__init__(*args, cause=cause)
        self.driver = driver


class ConfigurationError(Exception):
    pass


class RuntimeError(Exception):
    pass


class ResultError(Exception):
    """The broker did not return a usable execution result. The message names the execution."""


class StoredResultFormatError(ResultError):
    """The stored result is an older format. The message tells the user to re-run."""


def stored_result_format_message(execution_id: str) -> str:
    """Bytes that are not Parquet. A pickle is this case."""
    return (
        f"Couldn't read the result for execution {execution_id}. "
        "It was saved in an older format that this version of foreverbull can't load. "
        "Run the backtest again with `fbull backtest run` to store a new result."
    )


def stored_result_damaged_message(execution_id: str) -> str:
    """Parquet that cannot be opened or decoded. This is not an older format."""
    return (
        f"Couldn't read the result for execution {execution_id}. "
        "The stored result is damaged, so it can't be loaded. "
        "Run the backtest again with `fbull backtest run` to store a new result. "
        "If this happens again, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
    )
