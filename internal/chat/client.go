package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	chatAPIBaseURL = "https://chat.googleapis.com/v1"
	httpTimeout    = 20 * time.Second
	maxBodyBytes   = 2 << 20
	maxPageSize    = 100
)

// TokenProvider supplies a valid OAuth 2.0 Bearer token.
type TokenProvider interface {
	AccessToken(ctx context.Context) (string, error)
}

// Message represents a message in a Google Chat Space.
type Message struct {
	Name       string    `json:"name"`
	Text       string    `json:"text"`
	CreateTime time.Time `json:"createTime"`
	SenderName string    `json:"senderName"`
	SenderType string    `json:"senderType"`
}

// Client defines the Google Chat operations needed by the status scheduler.
type Client interface {
	ListMessages(ctx context.Context, spaceID string, pageSize int) ([]Message, error)
	SendMessage(ctx context.Context, spaceID string, text string) (Message, error)
}

// GoogleChatClient calls the Google Chat REST API v1 using OAuth 2.0.
type GoogleChatClient struct {
	tokens     TokenProvider
	httpClient *http.Client
	baseURL    string
	webhookURL string
}

// NewGoogleChatClient returns a GoogleChatClient backed by the provided TokenProvider.
func NewGoogleChatClient(tokens TokenProvider) (*GoogleChatClient, error) {
	if tokens == nil {
		return nil, errors.New("tokens provider is required")
	}
	return &GoogleChatClient{
		tokens:     tokens,
		httpClient: &http.Client{Timeout: httpTimeout},
		baseURL:    chatAPIBaseURL,
	}, nil
}

// SetWebhookURL configures an optional incoming webhook URL for tight single-newline formatting on SendMessage.
func (c *GoogleChatClient) SetWebhookURL(webhookURL string) {
	c.webhookURL = strings.TrimSpace(webhookURL)
}

type apiMessage struct {
	Name       string `json:"name"`
	Text       string `json:"text"`
	CreateTime string `json:"createTime"`
	Sender     struct {
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"sender"`
}

type listMessagesResponse struct {
	Messages []apiMessage `json:"messages"`
}

// ListMessages fetches recent messages from the specified Space ordered oldest-first.
func (c *GoogleChatClient) ListMessages(ctx context.Context, spaceID string, pageSize int) ([]Message, error) {
	if !strings.HasPrefix(spaceID, "spaces/") {
		return nil, fmt.Errorf("invalid spaceID %q", spaceID)
	}
	if pageSize <= 0 || pageSize > maxPageSize {
		pageSize = maxPageSize
	}

	token, err := c.tokens.AccessToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("get access token: %w", err)
	}

	u, err := url.Parse(fmt.Sprintf("%s/%s/messages", c.baseURL, spaceID))
	if err != nil {
		return nil, fmt.Errorf("parse chat url: %w", err)
	}
	q := u.Query()
	q.Set("pageSize", strconv.Itoa(pageSize))
	q.Set("orderBy", "createTime desc")
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("build list request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list messages: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("read list response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("google chat list error (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed listMessagesResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode list response: %w", err)
	}

	out := make([]Message, 0, len(parsed.Messages))
	for i := len(parsed.Messages) - 1; i >= 0; i-- {
		m := parsed.Messages[i]
		ts, err := time.Parse(time.RFC3339Nano, m.CreateTime)
		if err != nil {
			continue
		}
		out = append(out, Message{
			Name:       m.Name,
			Text:       m.Text,
			CreateTime: ts,
			SenderName: m.Sender.Name,
			SenderType: m.Sender.Type,
		})
	}
	return out, nil
}

const (
	rangePageSize = 1000
	maxRangePages = 50
)

// ListMessagesRange returns every message created in [from, to) in the Space, oldest
// first, following all result pages.
func (c *GoogleChatClient) ListMessagesRange(ctx context.Context, spaceID string, from, to time.Time) ([]Message, error) {
	if !strings.HasPrefix(spaceID, "spaces/") {
		return nil, fmt.Errorf("invalid spaceID %q", spaceID)
	}
	// The API accepts only > and < on createTime (no >= or <=), with RFC-3339 timestamps.
	if now := time.Now().Add(time.Minute); to.After(now) {
		to = now
	}
	filter := fmt.Sprintf(`createTime > "%s" AND createTime < "%s"`, from.Add(-time.Second).Format(time.RFC3339), to.Format(time.RFC3339))

	var out []Message
	pageToken := ""
	for page := 0; page < maxRangePages; page++ {
		token, err := c.tokens.AccessToken(ctx)
		if err != nil {
			return nil, fmt.Errorf("get access token: %w", err)
		}
		u, err := url.Parse(fmt.Sprintf("%s/%s/messages", c.baseURL, spaceID))
		if err != nil {
			return nil, fmt.Errorf("parse chat url: %w", err)
		}
		q := u.Query()
		q.Set("pageSize", strconv.Itoa(rangePageSize))
		q.Set("orderBy", "createTime asc")
		q.Set("filter", filter)
		if pageToken != "" {
			q.Set("pageToken", pageToken)
		}
		u.RawQuery = q.Encode()

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, fmt.Errorf("build list request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("list messages: %w", err)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes*8))
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("read list response: %w", err)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("google chat list error (%d): %s", resp.StatusCode, apiErrorMessage(body))
		}
		var parsed struct {
			Messages      []apiMessage `json:"messages"`
			NextPageToken string       `json:"nextPageToken"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			return nil, fmt.Errorf("decode list response: %w", err)
		}
		for _, m := range parsed.Messages {
			ts, err := time.Parse(time.RFC3339Nano, m.CreateTime)
			if err != nil {
				continue
			}
			out = append(out, Message{Name: m.Name, Text: m.Text, CreateTime: ts, SenderName: m.Sender.Name, SenderType: m.Sender.Type})
		}
		if parsed.NextPageToken == "" {
			return out, nil
		}
		pageToken = parsed.NextPageToken
	}
	return out, fmt.Errorf("stopped after %d pages of messages", maxRangePages)
}

// SendMessage posts a text message to the specified Google Chat Space.
func (c *GoogleChatClient) SendMessage(ctx context.Context, spaceID string, text string) (Message, error) {
	if !strings.HasPrefix(spaceID, "spaces/") {
		return Message{}, fmt.Errorf("invalid spaceID %q", spaceID)
	}
	if strings.TrimSpace(text) == "" {
		return Message{}, errors.New("message text cannot be empty")
	}

	payload, err := json.Marshal(struct {
		Text string `json:"text"`
	}{Text: text})
	if err != nil {
		return Message{}, fmt.Errorf("encode message payload: %w", err)
	}

	endpoint := fmt.Sprintf("%s/%s/messages", c.baseURL, spaceID)
	useWebhook := c.webhookURL != ""
	if useWebhook {
		endpoint = c.webhookURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return Message{}, fmt.Errorf("build send request: %w", err)
	}
	if !useWebhook {
		token, err := c.tokens.AccessToken(ctx)
		if err != nil {
			return Message{}, fmt.Errorf("get access token: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return Message{}, fmt.Errorf("send message: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return Message{}, fmt.Errorf("read send response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Message{}, fmt.Errorf("google chat send error (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var created apiMessage
	if err := json.Unmarshal(body, &created); err != nil {
		return Message{}, fmt.Errorf("decode send response: %w", err)
	}
	var ts time.Time
	if created.CreateTime != "" {
		var parseErr error
		ts, parseErr = time.Parse(time.RFC3339Nano, created.CreateTime)
		if parseErr != nil {
			return Message{}, fmt.Errorf("parse created message time: %w", parseErr)
		}
	}
	return Message{
		Name:       created.Name,
		Text:       created.Text,
		CreateTime: ts,
		SenderName: created.Sender.Name,
		SenderType: created.Sender.Type,
	}, nil
}

// apiErrorMessage returns the "message" of a Google API error body, or the trimmed body.
func apiErrorMessage(body []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error.Message != "" {
		return e.Error.Message
	}
	msg := strings.TrimSpace(string(body))
	if len(msg) > 300 {
		msg = msg[:300] + "…"
	}
	return msg
}
