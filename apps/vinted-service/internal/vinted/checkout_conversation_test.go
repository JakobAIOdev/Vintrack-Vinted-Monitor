package vinted

import (
	"encoding/json"
	"io"
	"testing"

	"vintrack-vinted/internal/session"
)

func TestBuyConversationUsesTheMessagingInquiry(t *testing.T) {
	client, transport := testClient(fakeHTTPResult{status: 200, body: `{"conversation_id":"0b7e6f4e-3a1d-4c55-9a2b-6f1e2d3c4b5a","inquiry_id":"1","transaction_id":"77"}`})
	id, err := client.createBuyTransaction(12345678901, 456)
	if err != nil || id != 77 || len(transport.requests) != 1 {
		t.Fatalf("unexpected transaction result: %v", err)
	}
	req := transport.requests[0]
	if req.Method != "POST" || req.URL.Host != "api.vinted.cz" || req.URL.Path != "/messaging/main/inquiries" {
		t.Fatalf("wrong inquiry endpoint: %s %s", req.Method, req.URL)
	}
	if req.Header.Get("Origin") != "https://www.vinted.cz" || req.Header.Get("Referer") != "https://www.vinted.cz/items/12345678901" || req.Header.Get("Sec-Fetch-Site") != "same-site" {
		t.Fatalf("inquiry headers = %v", req.Header)
	}
	body, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if string(payload["item_ids"]) != `["12345678901"]` || string(payload["receiver_id"]) != `"456"` || len(payload) != 2 {
		t.Fatalf("inquiry did not send string target IDs: %s", body)
	}
}

func TestBuyConversationAcceptsOnlyExplicitSafeTransactionIDs(t *testing.T) {
	for _, tc := range []struct {
		body string
		want int64
	}{
		{`{"conversation_id":"0b7e6f4e-3a1d-4c55-9a2b-6f1e2d3c4b5a","transaction_id":"77"}`, 77},
		{`{"transaction_id":77}`, 77},
		{`{"transaction_id":"9007199254740991"}`, maxCheckoutSafeID},
		{`{"transaction_id":9007199254740991}`, maxCheckoutSafeID},
		{`{}`, 0},
		{`{"conversation_id":"0b7e6f4e-3a1d-4c55-9a2b-6f1e2d3c4b5a"}`, 0},
		{`{"transaction":{"id":77}}`, 0},
		{`{"conversation":{"transaction":{"id":77}}}`, 0},
		{`{"transaction_id":0}`, 0},
		{`{"transaction_id":"0"}`, 0},
		{`{"transaction_id":-1}`, 0},
		{`{"transaction_id":77.5}`, 0},
		{`{"transaction_id":7.7e1}`, 0},
		{`{"transaction_id":9007199254740992}`, 0},
		{`{"transaction_id":"9007199254740992"}`, 0},
		{`{"transaction_id":"not-an-id"}`, 0},
		{`{"transaction_id":"077"}`, 0},
		{`{"transaction_id":"+77"}`, 0},
		{`{"transaction_id":" 77"}`, 0},
		{`{"transaction_id":true}`, 0},
		{`{"transaction_id":null}`, 0},
		{`{"transaction_id":9223372036854775808}`, 0},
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
	for _, body := range []string{`{"conversation_id":"0b7e6f4e-3a1d-4c55-9a2b-6f1e2d3c4b5a"}`, `{"transaction_id":77.5}`, `{"transaction_id":"9007199254740992"}`} {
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
