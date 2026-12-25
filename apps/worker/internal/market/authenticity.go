package market

import (
	"slices"
	"strings"
)

// fraudProne lists brands and products that are copied or used for scams so
// often that a low price is as likely to be a trap as a bargain. Each entry is a
// phrase of whole, folded words looked up in brand and title.
var fraudProne = phraseList(
	"louis vuitton", "gucci", "chanel", "dior", "hermes", "prada", "miu miu", "balenciaga", "fendi", "goyard",
	"celine", "bottega veneta", "saint laurent", "ysl", "loewe", "versace", "givenchy", "burberry", "moncler",
	"canada goose", "stone island", "c.p. company", "cp company", "off white", "chrome hearts", "amiri",
	"golden goose", "alexander mcqueen", "christian louboutin", "louboutin", "rolex", "cartier", "omega", "breitling",
	"van cleef", "van cleef arpels", "tiffany", "supreme", "bape", "a bathing ape", "fear of god", "essentials fear of god",
	"yeezy", "travis scott", "corteiz", "trapstar", "syna world", "hellstar", "sp5der", "arcteryx", "arc teryx",
	// Phones attract scams rather than copies; the advice is the same.
	"iphone", "airpods", "labubu", "pop mart", "dyson airwrap", "dyson supersonic",
)

// priceFloors are deliberately low asking prices in EUR below which a genuine
// item of that brand and kind is practically never offered. Listings below
// them are not evidence for a market price: a page full of copies would
// otherwise turn the price of a copy into the market price.
var priceFloors = []struct {
	brand string
	types typeSet
	euros int64
}{
	{"louis vuitton", typeHandbag, 130}, {"chanel", typeHandbag, 350}, {"hermes", typeHandbag, 300},
	{"goyard", typeHandbag, 300}, {"gucci", typeHandbag, 80}, {"prada", typeHandbag, 80}, {"dior", typeHandbag, 120},
	{"fendi", typeHandbag, 80}, {"celine", typeHandbag, 80}, {"bottega veneta", typeHandbag, 100},
	{"balenciaga", typeHandbag, 80}, {"balenciaga", typeShoes, 50}, {"saint laurent", typeHandbag, 80},
	{"moncler", typeJacket, 70}, {"canada goose", typeJacket, 90}, {"rolex", typeWatch, 800},
	{"cartier", typeWatch, 250}, {"omega", typeWatch, 100}, {"breitling", typeWatch, 200},
}

// euroRates roughly convert EUR limits; precision does not matter for them.
var euroRates = map[string]float64{
	"EUR": 1, "GBP": 0.87, "USD": 1.1, "PLN": 4.3, "RON": 5, "CZK": 25, "SEK": 11, "DKK": 7.5, "HUF": 400,
}

// FromEuros converts an EUR amount to minor units of a currency.
func FromEuros(euros int64, currency string) int64 {
	rate, known := euroRates[strings.ToUpper(strings.TrimSpace(currency))]
	if !known {
		rate = 1
	}
	return int64(float64(euros*100) * rate)
}

// FraudProne reports whether a low price is no good news on its own.
func FraudProne(title, brand string) bool {
	return containsPhrase(brand, fraudProne) || containsPhrase(title, fraudProne)
}

// ImplausiblyCheap reports a price below the brand's plausible minimum.
func ImplausiblyCheap(listing Listing) bool {
	item := extractFeatures(listing)
	return belowPriceFloor(listing, &item)
}

// compoundEnds are words that brands end in and that sellers write separately
// without any intent, as in "Spider-Man" or "Play-Station".
var compoundEnds = wordSet("man boy station mobil land ball bull wear line works wheels bear star")

// DisguisedBrand reports a title that breaks up the brand it is filed under, as
// in "asi-cs" for Asics. Sellers of copies do this to escape brand checks.
func DisguisedBrand(title, brand string) bool {
	brandTokens := tokenize(brand)
	for _, word := range strings.Fields(fold(title)) {
		parts := tokenize(word)
		if len(parts) < 2 || has(compoundEnds, parts[len(parts)-1]) {
			continue
		}
		if joined := strings.Join(parts, ""); len(joined) >= 4 && slices.Contains(brandTokens, joined) {
			return true
		}
	}
	return false
}

func belowPriceFloor(listing Listing, item *features) bool {
	if item.special != 0 {
		return false
	}
	for _, floor := range priceFloors {
		if item.types&floor.types != 0 && listing.PriceMinor < FromEuros(floor.euros, listing.Currency) &&
			strings.Contains(" "+strings.Join(tokenize(listing.Brand), " ")+" ", " "+floor.brand+" ") {
			return true
		}
	}
	return false
}

func phraseList(phrases ...string) []string {
	folded := make([]string, len(phrases))
	for index, phrase := range phrases {
		folded[index] = " " + strings.Join(tokenize(phrase), " ") + " "
	}
	return folded
}

func containsPhrase(text string, phrases []string) bool {
	folded := " " + strings.Join(tokenize(text), " ") + " "
	return slices.ContainsFunc(phrases, func(phrase string) bool { return strings.Contains(folded, phrase) })
}
