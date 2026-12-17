package vinted

import (
	"encoding/json"
	"io"
	"testing"

	"vintrack-vinted/internal/session"
)

func TestBuyTransactionUsesTheRegionalMessagingInquiry(t *testing.T) {
	client, transport := testClient(fakeHTTPResult{status: 200, body: `{"conversation_id":"1","inquiry_id":"2","transaction_id":"77"}`})
	id, err := client.createBuyTransaction(12345678901, 456)
	if err != nil || id != 77 || len(transport.requests) != 1 {
		t.Fatalf("unexpected transaction result: %v", err)
	}
	req := transport.requests[0]
	if req.Method != "POST" || req.URL.Host != "api.vinted.cz" || req.URL.Path != "/messaging/main/inquiries" {
		t.Fatal("wrong inquiry endpoint")
	}
	if req.Header.Get("Sec-Fetch-Site") != "same-site" || req.Header.Get("Origin") != "https://www.vinted.cz" {
		t.Fatal("inquiry did not look like a same-site request from the account host")
	}
	body, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	items, _ := payload["item_ids"].([]interface{})
	if len(items) != 1 || items[0] != "12345678901" || payload["receiver_id"] != "456" || len(payload) != 2 {
		t.Fatal("inquiry request did not use the observed string IDs")
	}
}

// A region that does not serve the messaging route answers 404 and created
// nothing there; only then is the earlier conversation endpoint used.
func TestBuyTransactionFallsBackToConversationOnlyAfterInquiry404(t *testing.T) {
	client, transport := testClient(fakeHTTPResult{status: 404, body: `not found`}, fakeHTTPResult{status: 200, body: `{"conversation":{"transaction":{"id":77}}}`})
	id, err := client.createBuyTransaction(12345678901, 456)
	if err != nil || id != 77 || len(transport.requests) != 2 {
		t.Fatalf("unexpected transaction result: %v", err)
	}
	req := transport.requests[1]
	if req.Method != "POST" || req.URL.Host != "www.vinted.cz" || req.URL.Path != "/api/v2/conversations" || req.Header.Get("Sec-Fetch-Site") != "same-origin" {
		t.Fatal("wrong conversation endpoint")
	}
	body, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["initiator"] != "buy" || payload["item_id"] != float64(12345678901) || payload["opposite_user_id"] != float64(456) || len(payload) != 3 {
		t.Fatal("conversation request did not use numeric target IDs")
	}

	for _, status := range []int{400, 401, 403, 429, 500, 503} {
		client, transport := testClient(fakeHTTPResult{status: status, body: `{}`}, fakeHTTPResult{status: 200, body: `{"transaction":{"id":77}}`})
		if id, err := client.createBuyTransaction(123, 456); err == nil || id != 0 || len(transport.requests) != 1 {
			t.Fatalf("inquiry HTTP %d was retried on another endpoint", status)
		}
	}
	client, transport = testClient(fakeHTTPResult{status: 200, body: `{"transaction_id":"077"}`}, fakeHTTPResult{status: 200, body: `{"transaction":{"id":77}}`})
	if id, err := client.createBuyTransaction(123, 456); err == nil || id != 0 || len(transport.requests) != 1 {
		t.Fatal("malformed inquiry transaction ID was replaced by another endpoint")
	}
}

func TestBuyConversationAcceptsOnlyExplicitSafeTransactionIDs(t *testing.T) {
	for _, tc := range []struct {
		body string
		want int64
	}{
		{`{"conversation":{"id":999,"transaction":{"id":77}}}`, 77},
		{`{"transaction":{"id":77}}`, 77},
		{`{"transaction":{"id":"77"}}`, 77},
		{`{"transaction":{"id":9007199254740991}}`, maxCheckoutSafeID},
		{`{"id":77}`, 0},
		{`{"conversation":{"id":77}}`, 0},
		{`{"nested":{"transaction":{"id":77}}}`, 0},
		{`{"conversation":{"transaction":{"id":0}}}`, 0},
		{`{"transaction":{"id":-1}}`, 0},
		{`{"transaction":{"id":77.5}}`, 0},
		{`{"transaction":{"id":9007199254740992}}`, 0},
		{`{"transaction":{"id":"9007199254740992"}}`, 0},
		{`{"transaction":{"id":"not-an-id"}}`, 0},
		{`{"transaction":{"id":"077"}}`, 0},
		{`{"transaction":{"id":"+77"}}`, 0},
		{`{"transaction":{"id":true}}`, 0},
		{`{"transaction":{"id":null}}`, 0},
		{`{"transaction":{"id":9223372036854775808}}`, 0},
		{`{"conversation":{"transaction":{"id":-1}},"transaction":{"id":77}}`, 0},
		{`<html>invalid</html>`, 0},
	} {
		t.Run(tc.body, func(t *testing.T) {
			client, transport := testClient(fakeHTTPResult{status: 200, body: tc.body})
			id, err := client.createBuyTransaction(123, 456)
			if tc.want > 0 {
				if err != nil || id != tc.want {
					t.Fatalf("explicit transaction not accepted: %v", err)
				}
			} else if err == nil || id != 0 {
				t.Fatal("invalid transaction ID accepted")
			}
			if len(transport.requests) != 1 {
				t.Fatal("unexpected extra request")
			}
		})
	}
}

func TestPrepareCheckoutNeverBuildsWithoutVerifiedTransactionID(t *testing.T) {
	for _, body := range []string{`{"conversation":{"id":77}}`, `{"transaction":{"id":77.5}}`, `{"conversation":{"transaction":{"id":9007199254740992}}}`} {
		client, transport := testClient(fakeHTTPResult{status: 200, body: body})
		var checkpoints []string
		_, err := client.PrepareCheckout(123, 456, func(link session.CheckoutLink) error { checkpoints = append(checkpoints, link.Status); return nil }, CheckoutPreferences{Shipping: "home", Payment: "paypal"})
		if err == nil || len(transport.requests) != 1 || len(checkpoints) != 1 || checkpoints[0] != "transaction_creating" {
			t.Fatal("checkout advanced without a verified transaction")
		}
	}
}

func TestBuyConversationRejectsUnsafeRequestIDsBeforeNetwork(t *testing.T) {
	for _, ids := range [][2]int64{{0, 456}, {123, -1}, {maxCheckoutSafeID + 1, 456}, {123, maxCheckoutSafeID + 1}} {
		client, transport := testClient()
		if _, err := client.createBuyTransaction(ids[0], ids[1]); err == nil || len(transport.requests) != 0 {
			t.Fatal("invalid target reached conversation endpoint")
		}
	}
}
