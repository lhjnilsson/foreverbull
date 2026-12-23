package securitymaster

// ValidFIGI reports whether figi is a Bloomberg OpenFIGI identifier:
// twelve characters, BBG prefix, consonants and digits in the first
// eleven (no vowels), and the OMG FIGI check digit in the last place.
func ValidFIGI(figi string) bool {
	if len(figi) != 12 || figi[0] != 'B' || figi[1] != 'B' || figi[2] != 'G' {
		return false
	}
	if figi[11] < '0' || figi[11] > '9' {
		return false
	}
	sum := 0
	double := false
	for i := 10; i >= 0; i-- {
		n, ok := figiValue(figi[i])
		if !ok {
			return false
		}
		if double {
			n *= 2
		}
		sum += n/10 + n%10
		double = !double
	}
	return figi[11] == byte('0'+(10-sum%10)%10)
}

func figiValue(c byte) (int, bool) {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0'), true
	case c >= 'A' && c <= 'Z' && c != 'A' && c != 'E' && c != 'I' && c != 'O' && c != 'U':
		return int(c-'A') + 10, true
	default:
		return 0, false
	}
}
