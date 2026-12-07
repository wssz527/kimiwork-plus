package platform

import (
	"cmp"
	"strings"
)

func IsDecimal(value string) bool {
	if value == "" {
		return false
	}
	for i := range len(value) {
		if b := value[i]; b < '0' || b > '9' {
			return false
		}
	}
	return true
}

func CompareDecimal(a, b string) int {
	if order := cmp.Compare(len(a), len(b)); order != 0 {
		return order
	}
	return strings.Compare(a, b)
}

func ComparePrerelease(a, b []string) int {
	if len(a) == 0 {
		if len(b) == 0 {
			return 0
		}
		return 1
	}
	if len(b) == 0 {
		return -1
	}
	for i := range min(len(a), len(b)) {
		x, y := a[i], b[i]
		xNumber, yNumber := IsDecimal(x), IsDecimal(y)
		switch {
		case xNumber && yNumber:
			if order := CompareDecimal(x, y); order != 0 {
				return order
			}
		case xNumber:
			return -1
		case yNumber:
			return 1
		default:
			if order := strings.Compare(x, y); order != 0 {
				return order
			}
		}
	}
	return cmp.Compare(len(a), len(b))
}

func ValidReasonCode(value string, minimum, maximum int) bool {
	if len(value) == 0 || len(value) < minimum || len(value) > maximum || value[0] < 'a' || value[0] > 'z' {
		return false
	}
	for i := 1; i < len(value); i++ {
		if !reasonCharacter(value[i], "_", false) {
			return false
		}
	}
	return true
}

func FilterReasonCode(value, punctuation string, limit int, uppercase bool) string {
	var out strings.Builder
	for i := range len(value) {
		if reasonCharacter(value[i], punctuation, uppercase) {
			out.WriteByte(value[i])
		}
		if out.Len() >= limit {
			break
		}
	}
	return out.String()
}

func reasonCharacter(value byte, punctuation string, uppercase bool) bool {
	return value >= 'a' && value <= 'z' || value >= '0' && value <= '9' ||
		uppercase && value >= 'A' && value <= 'Z' || strings.IndexByte(punctuation, value) >= 0
}
