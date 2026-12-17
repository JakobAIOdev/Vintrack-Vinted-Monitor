package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vintrack-vinted/internal/vinted"
)

func TestMessagingRoutesRequireVintrackUser(t *testing.T) {
	server := NewServer(nil, "")
	id := "0b7e6f4e-3a1d-4c55-9a2b-6f1e2d3c4b5a"
	conversation := httptest.NewRequest("GET", "/api/messages/conversations/"+id, nil)
	conversation.SetPathValue("id", id)
	for name, call := range map[string]func(http.ResponseWriter){
		"inbox": func(w http.ResponseWriter) {
			server.handleInbox(w, httptest.NewRequest("GET", "/api/messages/inbox", nil))
		},
		"conversation": func(w http.ResponseWriter) { server.handleConversationReplies(w, conversation) },
		"reply": func(w http.ResponseWriter) {
			server.handleReplyToConversation(w, httptest.NewRequest("POST", "/api/messages/reply", strings.NewReader(`{"conversation_id":"`+id+`","message":"hi"}`)))
		},
	} {
		response := httptest.NewRecorder()
		call(response)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("%s status = %d, want 401", name, response.Code)
		}
	}
}

func TestMessagingRoutesRejectNonUUIDConversationIDs(t *testing.T) {
	manager := newSessionTestManager(t)
	if err := manager.Store(keepAliveSession("member")); err != nil {
		t.Fatal(err)
	}
	server := &Server{sessions: manager}

	for _, id := range []string{"12345", "not-a-uuid", "0b7e6f4e3a1d4c559a2b6f1e2d3c4b5a"} {
		request := httptest.NewRequest("GET", "/api/messages/conversations/"+id, nil)
		request.SetPathValue("id", id)
		request.Header.Set("X-User-ID", "member")
		response := httptest.NewRecorder()
		server.handleConversationReplies(response, request)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("conversation %q status = %d, want 400", id, response.Code)
		}
	}

	for _, body := range []string{
		`{"conversation_id":12345,"message":"hi"}`,
		`{"conversation_id":"12345","message":"hi"}`,
		`{"conversation_id":"../../api/v2/users/current","message":"hi"}`,
		`{"message":"hi"}`,
	} {
		request := httptest.NewRequest("POST", "/api/messages/reply", strings.NewReader(body))
		request.Header.Set("X-User-ID", "member")
		response := httptest.NewRecorder()
		server.handleReplyToConversation(response, request)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("reply %s status = %d, want 400", body, response.Code)
		}
	}
}

func TestWriteMessagingErrorIsSanitized(t *testing.T) {
	tests := []struct {
		name   string
		action string
		err    error
		status int
		code   string
	}{
		{"invalid id", "fetch conversation", vinted.ErrInvalidConversationID, 400, ""},
		{"rate limited", "fetch inbox", &vinted.UpstreamHTTPError{Operation: "fetch inbox", StatusCode: 429, Message: "synthetic private"}, 503, "vinted_rate_limited"},
		{"conversation missing", "fetch conversation", &vinted.UpstreamHTTPError{StatusCode: 404}, 404, "vinted_conversation_not_found"},
		{"inbox route missing", "fetch inbox", &vinted.UpstreamHTTPError{StatusCode: 404}, 502, "vinted_messaging_unavailable"},
		{"forbidden", "send reply", &vinted.UpstreamHTTPError{StatusCode: 403, Message: "synthetic private"}, 502, "vinted_messaging_rejected"},
		{"unauthorized", "send reply", &vinted.AuthError{StatusCode: 401, Message: "synthetic private"}, 502, "vinted_messaging_rejected"},
		{"other", "fetch inbox", errors.New("parse inbox response: synthetic private"), 502, "vinted_messaging_unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			writeMessagingError(response, tt.action, tt.err)
			if response.Code != tt.status {
				t.Fatalf("status = %d, want %d", response.Code, tt.status)
			}
			if strings.Contains(response.Body.String(), "synthetic private") {
				t.Fatalf("response leaks upstream text: %s", response.Body.String())
			}
			var body map[string]string
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if tt.code != "" && body["code"] != tt.code {
				t.Fatalf("code = %q, want %q", body["code"], tt.code)
			}
		})
	}
}

func TestSendMessageRejectsInvalidTargets(t *testing.T) {
	manager := newSessionTestManager(t)
	if err := manager.Store(keepAliveSession("member")); err != nil {
		t.Fatal(err)
	}
	server := &Server{sessions: manager}
	for _, body := range []string{
		`{"item_id":0,"seller_id":2,"message":"hi"}`,
		`{"item_id":-1,"seller_id":2,"message":"hi"}`,
		`{"item_id":1,"seller_id":-2,"message":"hi"}`,
		`{"item_id":"1","seller_id":2,"message":"hi"}`,
		`{"item_id":1,"seller_id":2,"message":" "}`,
	} {
		request := httptest.NewRequest("POST", "/api/messages/send", strings.NewReader(body))
		request.Header.Set("X-User-ID", "member")
		response := httptest.NewRecorder()
		server.handleSendMessage(response, request)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("send %s status = %d, want 400", body, response.Code)
		}
	}
}

func TestWriteSendMessageErrorSeparatesACreatedConversation(t *testing.T) {
	id := "0b7e6f4e-3a1d-4c55-9a2b-6f1e2d3c4b5a"
	response := httptest.NewRecorder()
	writeSendMessageError(response, &vinted.ConversationCreatedError{
		ConversationID: id,
		Err:            &vinted.UpstreamHTTPError{Operation: "send reply", StatusCode: 500, Message: "synthetic private"},
	})
	var body map[string]string
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusBadGateway || body["code"] != "vinted_message_not_sent" || body["conversation_id"] != id ||
		strings.Contains(response.Body.String(), "synthetic private") {
		t.Fatalf("created conversation answer = %d %s", response.Code, response.Body.String())
	}

	response = httptest.NewRecorder()
	writeSendMessageError(response, &vinted.UpstreamHTTPError{Operation: "start conversation", StatusCode: 429})
	if response.Code != http.StatusServiceUnavailable || strings.Contains(response.Body.String(), "conversation_id") {
		t.Fatalf("failed start answer = %d %s", response.Code, response.Body.String())
	}
}
