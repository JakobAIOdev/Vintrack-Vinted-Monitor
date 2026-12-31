package market

import "testing"

func TestNewDeal(t *testing.T) {
	first := Listing{ID: 100, SellerID: 7, Title: "PS5 Slim", Size: "", PriceMinor: 32000, Currency: "EUR"}
	with := func(change func(*Listing)) Listing {
		listing := first
		listing.ID = 200
		change(&listing)
		return listing
	}
	cases := []struct {
		name string
		next Listing
		want bool
	}{
		{"posted again", with(func(*Listing) {}), false},
		{"other spelling", with(func(l *Listing) { l.Title = "🎮 Ps5  slim!" }), false},
		{"a little cheaper", with(func(l *Listing) { l.PriceMinor = 30000 }), false},
		{"more expensive", with(func(l *Listing) { l.PriceMinor = 35000 }), false},
		{"clearly cheaper", with(func(l *Listing) { l.PriceMinor = 28000 }), true},
		{"other account", with(func(l *Listing) { l.SellerID = 8 }), true},
		{"unknown account", with(func(l *Listing) { l.SellerID = 0 }), true},
		{"other product", with(func(l *Listing) { l.Title = "PS5 Pro" }), true},
		{"other size", with(func(l *Listing) { l.Size = "42" }), true},
		{"same listing in another monitor", first, true},
		{"older listing seen later", with(func(l *Listing) { l.ID = 50 }), true},
	}
	for _, tc := range cases {
		// The first offer is known from a catalog page.
		index := NewIndex()
		index.Add("de", []Listing{first, tc.next})
		if got := index.NewDeal("de", tc.next); got != tc.want {
			t.Errorf("%s, known offer: new deal = %v, want %v", tc.name, got, tc.want)
		}
		// The first offer was a deal of a search with a price limit.
		index = NewIndex()
		if !index.NewDeal("de", first) {
			t.Errorf("%s: the first offer is no deal", tc.name)
		}
		if got := index.NewDeal("de", tc.next); got != tc.want {
			t.Errorf("%s, known deal: new deal = %v, want %v", tc.name, got, tc.want)
		}
		if !index.NewDeal("uk", tc.next) {
			t.Errorf("%s: another region's offers count", tc.name)
		}
	}
}

func TestNewDealMemoryIsBounded(t *testing.T) {
	index := NewIndex()
	for id := range int64(maxRememberedDeals + 50) {
		index.NewDeal("de", Listing{ID: id + 1, SellerID: id + 1, Title: "PS5", PriceMinor: 30000})
	}
	deals := index.region("de", false).deals
	if len(deals) != maxRememberedDeals || deals[len(deals)-1].id != maxRememberedDeals+50 {
		t.Errorf("%d deals remembered, last %d", len(deals), deals[len(deals)-1].id)
	}
}
