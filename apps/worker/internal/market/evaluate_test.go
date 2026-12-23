package market

import (
	"encoding/csv"
	"fmt"
	"math"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestEvaluateAgainstExport replays a CSV of public listings in detection order
// and reports how well the estimate predicts asking prices. It only runs with
// MARKET_EVAL_CSV set (columns: id, region, title, brand, price, size,
// condition, t, price_min, price_max, catalog_ids, query); use it before changing the word lists or
// thresholds in this package.
func TestEvaluateAgainstExport(t *testing.T) {
	path := os.Getenv("MARKET_EVAL_CSV")
	if path == "" {
		t.Skip("MARKET_EVAL_CSV is not set")
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	rows, err := csv.NewReader(file).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	column := map[string]int{}
	for index, name := range rows[0] {
		column[name] = index
	}
	rows = rows[1:]
	at := func(row []string, name string) string { return row[column[name]] }
	seconds := func(row []string) int64 { value, _ := strconv.ParseInt(at(row, "t"), 10, 64); return value }
	sort.SliceStable(rows, func(i, j int) bool { return seconds(rows[i]) < seconds(rows[j]) })

	type outcome struct {
		region               string
		query                bool
		capped               bool
		logError, spread     float64
		high, deal, estimate bool
		text                 string
	}
	index, random := NewIndex(), rand.New(rand.NewSource(1))
	seen := map[string]bool{}
	var outcomes []outcome
	var spent time.Duration
	for number, row := range rows {
		amount, err := strconv.ParseFloat(strings.Fields(at(row, "price"))[0], 64)
		if err != nil || amount <= 0 || seen[at(row, "id")] {
			continue
		}
		seen[at(row, "id")] = true
		id, _ := strconv.ParseInt(at(row, "id"), 10, 64)
		listing := Listing{
			ID: id, Title: at(row, "title"), Brand: at(row, "brand"), Size: at(row, "size"),
			Condition: at(row, "condition"), PriceMinor: int64(math.Round(amount * 100)), Currency: strings.Fields(at(row, "price"))[1],
			Categories: at(row, "catalog_ids"), SeenAt: time.Unix(seconds(row), 0),
		}
		capped := at(row, "price_max") != "" || at(row, "price_min") != ""
		if number > len(rows)/3 && (os.Getenv("MARKET_EVAL_ALL") != "" || random.Intn(8) == 0) {
			started := time.Now()
			estimate := index.Estimate(at(row, "region"), listing, listing.SeenAt)
			spent += time.Since(started)
			result := outcome{query: at(row, "query") != "", region: at(row, "region"), capped: capped, estimate: estimate != nil}
			if estimate != nil {
				result.logError = math.Log(float64(listing.PriceMinor) / float64(estimate.MedianMinor))
				result.high = estimate.Confidence == ConfidenceHigh
				result.deal = IsDeal(listing.PriceMinor, strings.Fields(at(row, "price"))[1], estimate)
				examples := ""
				for _, example := range estimate.Examples {
					examples += fmt.Sprintf("\n        %6d %s", example.PriceMinor/100, example.Title)
				}
				result.text = fmt.Sprintf("%s %q [%s] %d vs %d (%d-%d, n=%d, %s)%s", result.region, listing.Title, listing.Condition,
					listing.PriceMinor/100, estimate.MedianMinor/100, estimate.P25Minor/100, estimate.P75Minor/100, estimate.SampleSize, estimate.Confidence, examples)
			}
			outcomes = append(outcomes, result)
		}
		if !capped {
			index.Add(at(row, "region"), []Listing{listing})
		}
	}
	report := func(name string, keep func(outcome) bool) {
		var errors []float64
		total, deals := 0, 0
		within, double := 0, 0
		for _, item := range outcomes {
			if !keep(item) {
				continue
			}
			total++
			if !item.estimate {
				continue
			}
			absolute := math.Abs(item.logError)
			errors = append(errors, absolute)
			if absolute < 0.223 {
				within++
			}
			if absolute > math.Ln2 {
				double++
			}
			if item.deal {
				deals++
			}
		}
		if len(errors) == 0 {
			t.Logf("%-14s n=%d no estimates", name, total)
			return
		}
		sort.Float64s(errors)
		count := float64(len(errors))
		t.Logf("%-14s n=%5d coverage=%.2f medianError=%.3f within25%%=%.2f over2x=%.2f deals=%.2f", name, total,
			count/float64(total), errors[len(errors)/2], float64(within)/count, float64(double)/count, float64(deals)/count)
	}
	report("uncapped", func(o outcome) bool { return !o.capped })
	report("uncapped high", func(o outcome) bool { return !o.capped && (o.high || !o.estimate) })
	report("uncapped rough", func(o outcome) bool { return !o.capped && (!o.high || !o.estimate) })
	report("query", func(o outcome) bool { return !o.capped && o.query })
	report("query high", func(o outcome) bool { return !o.capped && o.query && (o.high || !o.estimate) })
	for _, region := range []string{"us", "pt", "fr", "be", "uk", "pl", "de"} {
		report("  "+region, func(o outcome) bool { return !o.capped && o.region == region })
	}
	report("capped", func(o outcome) bool { return o.capped })
	t.Logf("average time per estimate: %s", spent/time.Duration(max(1, len(outcomes))))
	shown := 0
	for _, position := range random.Perm(len(outcomes)) {
		if outcomes[position].deal && shown < 60 {
			t.Log("deal: " + outcomes[position].text)
			shown++
		}
	}
}
