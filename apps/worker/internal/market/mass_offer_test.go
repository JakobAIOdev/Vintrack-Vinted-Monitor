package market

import (
	"testing"
	"time"
)

func TestMassOffer(t *testing.T) {
	const title = "New Balance 530 lowmel sand kokoa"
	post := func(index *Index, title string, firstID int64, sellers, repeats int) {
		for number := range sellers * repeats {
			index.Add("de", []Listing{{
				ID: firstID + int64(number), SellerID: firstID + int64(number/repeats), Title: title, Brand: "New Balance", Size: "40",
				Condition: "Sehr gut", PriceMinor: 3500, Currency: "EUR", SeenAt: time.Now(),
			}})
		}
	}
	item := Listing{ID: 1, SellerID: 1, Title: title + " 38.5", Brand: "New Balance", Size: "38,5", Condition: "Sehr gut", PriceMinor: 3500, Currency: "EUR", SeenAt: time.Now()}
	for _, tc := range []struct {
		name            string
		title           string
		sellers, repeat int
		honest          int // further accounts with a single offer
		want            bool
	}{
		{"many accounts, many sizes", title, 5, 3, 4, true},
		{"one shop with many sizes", title, 1, 20, 0, false},
		{"many private sellers", title, 30, 1, 0, false},
		{"few of many accounts repeat", title, 4, 3, 40, false},
		{"plain title", "New Balance 530", 20, 5, 0, false},
	} {
		index, offered := NewIndex(), item
		post(index, tc.title, 1000, tc.sellers, tc.repeat)
		post(index, tc.title, 5000, tc.honest, 1)
		if tc.title != title {
			offered.Title = tc.title
		}
		if got := index.MassOffer("de", offered); got != tc.want {
			t.Errorf("%s: mass offer = %v, want %v", tc.name, got, tc.want)
		}
	}

	// Mass offers neither get a price nor set one for the genuine shoe.
	index := indexOf(stock{"New Balance 530", "New Balance", "40", 60, 14})
	post(index, title, 5000, 10, 4)
	if estimate := index.Estimate("de", item, time.Now()); estimate != nil {
		t.Errorf("a mass offer got a price: %+v", estimate)
	}
	item.Title = "New Balance 530 weiß"
	if estimate := index.Estimate("de", item, time.Now()); estimate == nil || estimate.SampleSize != 14 || estimate.MedianMinor < 5500 {
		t.Errorf("estimate = %+v, want the 14 genuine offers", estimate)
	}
	// The counts follow listings that leave the index.
	region := index.region("de", false)
	region.evict(0)
	if len(region.wordings) != 0 {
		t.Errorf("%d wordings left in an empty index", len(region.wordings))
	}
}
