package securitymaster

import (
	"errors"
	"regexp"
)

// ErrEmptySymbol is a pin or lookup whose ticker is blank.
var ErrEmptySymbol = errors.New("symbol is empty")

// ErrInvalidTicker is a ticker outside the stored shape: 1 to 32
// characters from A-Z, 0-9, and . ^ = _ -, with at least one letter or
// digit.
var ErrInvalidTicker = errors.New("ticker is not valid")

// ErrShareClassFIGI is a share-class FIGI that is not a Bloomberg FIGI.
var ErrShareClassFIGI = errors.New("share class FIGI is not valid")

// ErrCompositeFIGI is a composite FIGI that is not a Bloomberg FIGI.
var ErrCompositeFIGI = errors.New("composite FIGI is not valid")

// ErrSameFIGI is one value used as both the share-class and composite FIGI.
var ErrSameFIGI = errors.New("share class and composite FIGI are the same")

// tickerPattern is the stored ticker shape. The finance download path
// uses the same characters and the same 32-character cap.
var tickerPattern = regexp.MustCompile(`^[A-Z0-9.^=_-]{1,32}$`)

func checkTicker(symbol string) error {
	if symbol == "" {
		return ErrEmptySymbol
	}
	if !tickerPattern.MatchString(symbol) {
		return ErrInvalidTicker
	}
	for i := 0; i < len(symbol); i++ {
		c := symbol[i]
		if c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
			return nil
		}
	}
	return ErrInvalidTicker
}
