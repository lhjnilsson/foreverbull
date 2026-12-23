package securitymaster

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidFIGI(t *testing.T) {
	for _, tc := range []struct {
		figi  string
		valid bool
	}{
		{"BBG000B9XRY4", true}, // AAPL composite
		{"BBG001S5N8V8", true}, // AAPL share class
		{"BBG000BPH459", true}, // MSFT
		{"BBG000MM2P62", true}, // META composite
		{"BBG001SQCQC5", true}, // META share class
		{"BBG000BLNQ16", true}, // OpenFIGI check-digit example
		{"BBG00PN00016", true},
		{"BBG00PN00025", true},
		{"BBG00PIN0001", false}, // vowel
		{"BBG000B9XRY5", false}, // bad check digit
		{"BBG000B9XRY", false},
		{"KKG000B9XRY4", false},
		{"bbg000b9xry4", false},
		{"", false},
	} {
		assert.Equal(t, tc.valid, ValidFIGI(tc.figi), "%q", tc.figi)
	}
}
