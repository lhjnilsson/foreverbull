# Hand-built Yahoo chart fixtures

📝 `brk_b_handbuilt.json` and `bf_b_handbuilt.json` were not recorded from Yahoo. The other files in this directory were.

`brk_b_handbuilt.json` uses Berkshire Hathaway's real first session, `firstTradeDate` 831648600 (1996-05-09 13:30Z). The long name is the one that agrees with the recorded OpenFIGI answer for BRK/B.

`bf_b_handbuilt.json` does not. A live chart request for BF-B on 12 Dec 2026 returned HTTP 429, so the file keeps a parser-valid `firstTradeDate` of 1234567890. That number is not a listing date.
