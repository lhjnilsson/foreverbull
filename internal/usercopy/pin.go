package usercopy

import "fmt"

// PinHelp is the instrument pin command help.
const PinHelp = "Tell foreverbull which stock a ticker means. Needs the admin role when sign-in is on."

// PinAgain is the instrument pin command docstring.
const PinAgain = "Pinning the same ticker again replaces this pin. foreverbull keeps the old one in its history."

// PinForbidden is an account that is not an admin.
func PinForbidden() string {
	return "Your account can't pin tickers, so nothing was pinned. " +
		"Ask a foreverbull admin to give your account the admin role."
}

// PinShareClassFIGI refuses a share-class FIGI that is not 12 letters or digits.
func PinShareClassFIGI(symbol string) string {
	return fmt.Sprintf("%s wasn't pinned: the share-class FIGI must be 12 letters or digits, like BBG001S5N8V8. Check `--share-class`, then run `fbull instrument pin` again.", clipName(symbol))
}

// PinCompositeFIGI refuses a composite FIGI that is not 12 letters or digits.
func PinCompositeFIGI(symbol string) string {
	return fmt.Sprintf("%s wasn't pinned: the composite FIGI must be 12 letters or digits, like BBG001S5N8V8. Check `--composite`, then run `fbull instrument pin` again.", clipName(symbol))
}

// PinFIGISame refuses one value used as both FIGIs.
func PinFIGISame(symbol string) string {
	return fmt.Sprintf("%s wasn't pinned: the share-class and composite FIGIs must be different. Check `--share-class` and `--composite`, then run `fbull instrument pin` again.", clipName(symbol))
}

// PinConflict refuses a ticker and a share-class FIGI that name different stocks.
func PinConflict(symbol string) string {
	return fmt.Sprintf("%s wasn't pinned: foreverbull already has %s as a different stock than that share-class FIGI. Check the FIGIs, then run `fbull instrument pin` again.", clipName(symbol), clipName(symbol))
}

// PinStore is a pin the database did not save.
func PinStore() string {
	return "foreverbull couldn't save the pin. " + ReportIt
}

// PinSymbol refuses a ticker outside the stored shape. The bad text is not repeated.
func PinSymbol() string {
	return "The ticker wasn't pinned: it must be 1 to 32 letters, digits, or the characters `.` `^` `=` `_` `-`. Check the ticker, then run `fbull instrument pin` again."
}

// PinName refuses a name longer than 200 runes. symbol is the ticker.
func PinName(symbol string) string {
	return fmt.Sprintf("%s wasn't pinned: the name must be 200 characters or fewer. Check `--name`, then run `fbull instrument pin` again.", clipName(symbol))
}
