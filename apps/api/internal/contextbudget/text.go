// Package contextbudget applies the shared context estimate, not provider billing.
package contextbudget

import "unicode/utf8"

// Count quarter tokens so ASCII fragments share the same rounding across a cut.
func units(r rune) int {
	if r < utf8.RuneSelf {
		return 1
	}
	return 4
}

func textUnits(text string) int {
	total := 0
	for _, r := range text {
		total += units(r)
	}
	return total
}

func EstimateTokens(text string) int { return (textUnits(text) + 3) / 4 }

// HeadTail keeps two leading runes per trailing rune. The marker is retained
// even when it alone exceeds the budget, as in the original compactors.
func HeadTail(text, marker string, maxRunes, maxTokens int) string {
	left, right := 0, len(text)
	cost := textUnits(marker)
	available := maxRunes - utf8.RuneCountInString(marker)
	for i := 0; i < available && left < right; i++ {
		// Tail, head, head retains floor(2*n/3) runes from the start.
		decode := utf8.DecodeRuneInString
		if i%3 == 0 {
			decode = utf8.DecodeLastRuneInString
		}
		r, size := decode(text[left:right])
		cost += units(r)
		if (cost+3)/4 > maxTokens {
			break
		}
		if i%3 == 0 {
			right -= size
		} else {
			left += size
		}
	}
	return runes(text[:left]) + marker + runes(text[right:])
}

func Prefix(text, marker string, maxTokens int) string {
	cost := textUnits(marker)
	for i, r := range text {
		cost += units(r)
		if (cost+3)/4 > maxTokens {
			return runes(text[:i])
		}
	}
	return runes(text)
}

// Preserve the old []rune conversion's replacement of each malformed byte.
func runes(text string) string {
	if utf8.ValidString(text) {
		return text
	}
	return string([]rune(text))
}
