"""Redact a backtest run summary down to the lines that stay put.

Ids, chart URLs, and the progress line change every run. The metric
lines for the simple crossover over the demo dates come out the same.
"""

import re


_ANSI = re.compile(r"\x1b\[[0-9;]*[A-Za-z]")
_FINISHED = "Backtest finished:"


def stable_run_summary(output: str) -> str:
    """The finished line and the metric lines, with ids and progress removed.

    Column padding is collapsed so a different console width still matches.
    The result ends with a newline, which is what the external snapshot stores.
    """
    text = _ANSI.sub("", output).replace("\r", "\n")
    kept: list[str] = []
    started = False
    for raw in text.splitlines():
        line = " ".join(raw.split())
        if line == "":
            continue
        if not started:
            index = line.find(_FINISHED)
            if index == -1:
                continue
            started = True
            prefix = line[:index].rstrip()
            if prefix.endswith("✔"):
                line = "✔ " + line[index:]
            else:
                line = line[index:]
        if line.startswith(("Details:", "Charts:")):
            break
        kept.append(line)
    if not kept:
        raise AssertionError("run summary is missing")
    return "\n".join(kept) + "\n"
