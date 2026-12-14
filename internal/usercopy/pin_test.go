package usercopy

import "testing"

func TestPinSentences(t *testing.T) {
	if PinHelp != "Tell foreverbull which stock a ticker means. Needs the admin role when sign-in is on." {
		t.Fatalf("%s", PinHelp)
	}
	if PinAgain != "Pinning the same ticker again replaces this pin. foreverbull keeps the old one in its history." {
		t.Fatalf("%s", PinAgain)
	}
	if got, want := PinShareClassFIGI("BRK-B"), "BRK-B wasn't pinned: the share-class FIGI must be 12 letters or digits, like BBG001S5N8V8. Check `--share-class`, then run `fbull instrument pin` again."; got != want {
		t.Fatalf("%s", got)
	}
	if got, want := PinCompositeFIGI("BRK-B"), "BRK-B wasn't pinned: the composite FIGI must be 12 letters or digits, like BBG001S5N8V8. Check `--composite`, then run `fbull instrument pin` again."; got != want {
		t.Fatalf("%s", got)
	}
	if got, want := PinFIGISame("BRK-B"), "BRK-B wasn't pinned: the share-class and composite FIGIs must be different. Check `--share-class` and `--composite`, then run `fbull instrument pin` again."; got != want {
		t.Fatalf("%s", got)
	}
	if got, want := PinConflict("BRK-B"), "BRK-B wasn't pinned: foreverbull already has BRK-B as a different stock than that share-class FIGI. Check the FIGIs, then run `fbull instrument pin` again."; got != want {
		t.Fatalf("%s", got)
	}
	if got, want := PinStore(), "foreverbull couldn't save the pin. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."; got != want {
		t.Fatalf("%s", got)
	}
	if got, want := PinSymbol(), "The ticker wasn't pinned: it must be 1 to 32 letters, digits, or the characters `.` `^` `=` `_` `-`. Check the ticker, then run `fbull instrument pin` again."; got != want {
		t.Fatalf("%s", got)
	}
	if got, want := PinName("BRK-B"), "BRK-B wasn't pinned: the name must be 200 characters or fewer. Check `--name`, then run `fbull instrument pin` again."; got != want {
		t.Fatalf("%s", got)
	}
	if got, want := PinForbidden(), "Your account can't pin tickers, so nothing was pinned. Ask a foreverbull admin to give your account the admin role."; got != want {
		t.Fatalf("%s", got)
	}
}
