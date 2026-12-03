package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type staticToken struct{}

func (staticToken) AccessToken(context.Context) (string, error) { return "tok", nil }

func TestListMessagesRangeFollowsPagesAndFilters(t *testing.T) {
	var filters []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("missing bearer token")
		}
		if !strings.HasSuffix(r.URL.Path, "/spaces/AAA/messages") {
			t.Errorf("path = %s", r.URL.Path)
		}
		filters = append(filters, r.URL.Query().Get("filter"))
		resp := map[string]any{}
		switch r.URL.Query().Get("pageToken") {
		case "":
			resp["messages"] = []map[string]any{{"name": "spaces/AAA/messages/1", "text": "one", "createTime": "2026-11-03T05:00:00Z", "sender": map[string]string{"name": "users/1", "type": "HUMAN"}}}
			resp["nextPageToken"] = "p2"
		case "p2":
			resp["messages"] = []map[string]any{{"name": "spaces/AAA/messages/2", "text": "two", "createTime": "2026-11-04T05:00:00Z", "sender": map[string]string{"name": "users/bot", "type": "BOT"}}}
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	c, _ := NewGoogleChatClient(staticToken{})
	c.baseURL = srv.URL
	loc, _ := time.LoadLocation("Asia/Kolkata")
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	msgs, err := c.ListMessagesRange(context.Background(), "spaces/AAA", from, from.AddDate(0, 1, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Text != "one" || msgs[1].SenderType != "BOT" || msgs[0].SenderName != "users/1" {
		t.Fatalf("msgs = %+v", msgs)
	}
	want := `createTime >= "2026-11-01T00:00:00+05:30" AND createTime < "2026-12-01T00:00:00+05:30"`
	if len(filters) != 2 || filters[0] != want {
		t.Fatalf("filters = %q", filters)
	}
}
