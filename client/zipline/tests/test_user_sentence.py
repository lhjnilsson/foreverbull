from foreverbull_zipline.user_sentence import user_copy_status


# usercopy.ResultUnreadable. 204 bytes, so the status string's length varint
# is the two bytes cc 01. The same hex is decoded in
# TestEngineStatusBinDecodesAsAUserSentence.
RESULT_UNREADABLE = (
    "The backtest finished, but foreverbull couldn't read its result. "
    "This is a problem in foreverbull, not in your algo. "
    "Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
)
RESULT_UNREADABLE_STATUS_BIN = bytes.fromhex(
    "080912cc01546865206261636b746573742066696e69736865642c2062757420666f7265766572"
    "62756c6c20636f756c646e277420726561642069747320726573756c742e205468697320697320"
    "612070726f626c656d20696e20666f726576657262756c6c2c206e6f7420696e20796f75722061"
    "6c676f2e20506c65617365207265706f72742069742061742068747470733a2f2f676974687562"
    "2e636f6d2f6c686a6e696c73736f6e2f666f726576657262756c6c2f6973737565732077697468"
    "2074686973206d6573736167652e1a440a28747970652e676f6f676c65617069732e636f6d2f67"
    "6f6f676c652e7270632e4572726f72496e666f12180a09555345525f434f5059120b666f726576"
    "657262756c6c"
)


def test_user_copy_status_matches_the_grpc_status_proto():
    assert len(RESULT_UNREADABLE.encode()) > 127
    assert user_copy_status(9, RESULT_UNREADABLE) == RESULT_UNREADABLE_STATUS_BIN
