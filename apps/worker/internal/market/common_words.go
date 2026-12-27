package market

import "slices"

// A word that sellers use for many brands describes an item, as "striped" or
// "made in USA" do. The name of a product belongs to one brand. Counting
// brands tells the two apart in every language, without a list per language.
const (
	commonWordBrands = 6 // brands that must use a word
	// commonWordShare is the largest share one brand may have in its uses.
	commonWordShare = 0.7
	// The words are counted anew after this many new listings.
	commonWordRefresh = 2000
	commonWordFirst   = 200
)

// countCommonWords must be called with the region locked.
func (r *regionIndex) countCommonWords() {
	uses := make(map[string]map[string]int)
	for _, item := range r.entries {
		if len(item.features.brand) == 0 || item.features.types&everydayTypes == 0 {
			continue
		}
		// The first word joins labels such as "Polo Ralph Lauren" and "Polo".
		brand := item.features.brand[0]
		for _, token := range item.features.identity {
			brands := uses[token]
			if brands == nil {
				brands = make(map[string]int, 1)
				uses[token] = brands
			}
			brands[brand]++
		}
	}
	common := make(map[string]struct{})
	for token, brands := range uses {
		total, most := 0, 0
		for _, count := range brands {
			total += count
			most = max(most, count)
		}
		if len(brands) >= commonWordBrands && float64(most) <= commonWordShare*float64(total) {
			common[token] = struct{}{}
		}
	}
	r.common, r.uncounted = common, 0
}

// modelUses is how many listings must carry a code on clothing to make it a
// model. Many sellers put a stock number such as "#C56" into their titles.
const modelUses = 3

func (r *regionIndex) withoutStockNumbers(item *entry) *entry {
	models := item.features.models
	if item.features.types&clothingTypes == 0 || len(models) == 0 ||
		slices.ContainsFunc(models, func(model string) bool { return r.documents[model] >= modelUses }) {
		return item
	}
	cleaned := *item
	cleaned.features.models = nil
	cleaned.features.identity = slices.DeleteFunc(slices.Clone(item.features.identity), func(token string) bool { return slices.Contains(models, token) })
	return &cleaned
}

// plain reports whether a title names only a brand and a kind of item, such as
// "Ralph Lauren polo shirt, striped". Many of those together have a usual
// price even though none of them is a certain product.
func (f *features) plain(common map[string]struct{}) bool {
	if f.types&everydayTypes == 0 || len(f.brand) == 0 || len(f.models) > 0 || f.special != 0 || len(f.collab) > 0 {
		return false
	}
	for _, token := range f.identity {
		if !has(common, token) {
			return false
		}
	}
	return true
}
