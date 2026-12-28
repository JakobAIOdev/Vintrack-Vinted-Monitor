package market

import "strings"

const maxProductQueryWords = 6

// ProductQuery returns search words for the product a listing names, or "" when
// it names none. It is what a member would type to compare prices.
func ProductQuery(listing Listing) string {
	item := extractFeatures(listing)
	if !item.identifiable() {
		return ""
	}
	var words []string
	add := func(word string) {
		for _, known := range words {
			if known == word {
				return
			}
		}
		if len(words) < maxProductQueryWords {
			words = append(words, word)
		}
	}
	if item.types&typeGame == 0 {
		for _, word := range brandWords(listing.Brand) {
			if len(words) < 3 {
				add(word)
			}
		}
	}
	for _, word := range withoutSize(listingWords(listing), listing.Size) {
		_, joined := joinedPlatforms[word]
		switch {
		case joined:
			for _, part := range strings.Fields(joinedPlatforms[word]) {
				add(part)
			}
		case has(platformWords, word), has(variantWords, word), typeWords[word]&deviceTypes != 0, isModelNumber(word), word == item.height,
			containsWord(item.identity, word), isFamilyNumber(item.models, word):
			add(word)
		}
	}
	return strings.Join(words, " ")
}

// joinedPlatforms undoes the spellings titleWords introduces where sellers
// commonly write two words.
var joinedPlatforms = map[string]string{
	"switch2": "switch 2", "xboxone": "xbox one", "xbox360": "xbox 360", "xboxseries": "xbox series",
}

func containsWord(words []string, word string) bool {
	for _, candidate := range words {
		if candidate == word {
			return true
		}
	}
	return false
}

// isFamilyNumber recognises the "4" of "jordan4" and single-digit generations.
func isFamilyNumber(models []string, word string) bool {
	if len(word) > 2 {
		return false
	}
	return containsWord(models, word) || containsWord(models, "iphone"+word) || containsWord(models, "jordan"+word) || containsWord(models, "force"+word)
}
