package engine

// ResultUnread is a result the broker could not hand to the user because
// the manifest could not be read. The wrapped error is the raw cause and
// is logged, not shown.
type ResultUnread struct {
	Err error
}

func (e *ResultUnread) Error() string {
	if e == nil || e.Err == nil {
		return "result unread"
	}
	return e.Err.Error()
}

func (e *ResultUnread) Unwrap() error { return e.Err }
