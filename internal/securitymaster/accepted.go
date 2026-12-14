package securitymaster

import "context"

type acceptedKey struct{}

// Accepted is the file tickers one screen call has accepted. Create writes
// them in its own transaction, and only when every symbol was accepted.
type Accepted struct {
	Tickers []ScreenedTicker
}

// WithAccepted attaches a collector to ctx. A ctx that already has one is unchanged.
func WithAccepted(ctx context.Context) context.Context {
	if _, ok := ctx.Value(acceptedKey{}).(*Accepted); ok {
		return ctx
	}
	return context.WithValue(ctx, acceptedKey{}, &Accepted{})
}

// NoteAccepted records one accepted file ticker. A ctx without a collector
// drops it, which is the path that has not decided to store yet.
func NoteAccepted(ctx context.Context, in ScreenedTicker) {
	box, _ := ctx.Value(acceptedKey{}).(*Accepted)
	if box == nil {
		return
	}
	box.Tickers = append(box.Tickers, in)
}

// TakeAccepted is the tickers noted on ctx. Nil when none were collected.
func TakeAccepted(ctx context.Context) []ScreenedTicker {
	box, _ := ctx.Value(acceptedKey{}).(*Accepted)
	if box == nil || len(box.Tickers) == 0 {
		return nil
	}
	out := make([]ScreenedTicker, len(box.Tickers))
	copy(out, box.Tickers)
	return out
}
