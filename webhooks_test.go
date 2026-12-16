package pubnio

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

var webhookSecret = "whsec_" + base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))

const webhookBody = `{"id":"22222222-2222-4222-8222-222222222222","type":"post.published","version":1,"timestamp":"2026-12-02T15:00:00Z","workspaceId":"11111111-1111-4111-8111-111111111111","data":{"postId":"p1","revision":1,"targets":[]}}`

func signedHeaders(secret, id string, at time.Time, body string) http.Header {
	key, _ := base64.StdEncoding.DecodeString(secret[len("whsec_"):])
	timestamp := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + timestamp + "." + body))
	header := http.Header{}
	header.Set("webhook-id", id)
	header.Set("webhook-timestamp", timestamp)
	header.Set("webhook-signature", "v1,"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	return header
}

func reason(t *testing.T, err error) string {
	t.Helper()
	var verification *WebhookVerificationError
	if !errors.As(err, &verification) {
		t.Fatalf("err = %T %v", err, err)
	}
	return verification.Reason
}

func TestVerifyWebhookAcceptsAValidDelivery(t *testing.T) {
	now := time.Now()
	header := signedHeaders(webhookSecret, "msg_1", now, webhookBody)
	event, err := VerifyWebhook(webhookSecret, []byte(webhookBody), header, DefaultWebhookTolerance)
	if err != nil {
		t.Fatal(err)
	}
	data, ok := event.Data.(*WebhookPostPublishedData)
	if event.Type != "post.published" || !ok || data.PostID != "p1" || data.Revision != 1 {
		t.Errorf("event = %+v", event)
	}
}

func TestDecodeWebhookEventKeepsTheProfileFields(t *testing.T) {
	body := `{"id":"22222222-2222-4222-8222-222222222222","type":"post.published","version":1,"timestamp":"2026-12-02T15:00:00Z","workspaceId":"11111111-1111-4111-8111-111111111111","profileId":"33333333-3333-4333-8333-333333333333","profileExternalId":"customer-42","data":{"postId":"p1","revision":1,"targets":[]}}`
	event, err := DecodeWebhookEvent([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if event.ProfileID != "33333333-3333-4333-8333-333333333333" || event.ProfileExternalID != "customer-42" {
		t.Errorf("event = %+v", event)
	}
}

// The struct is generated from the protocol envelope: every required key and
// both profile keys are json fields of WebhookEvent.
func TestWebhookEventDeclaresTheEnvelopeKeys(t *testing.T) {
	fields := map[string]bool{}
	kind := reflect.TypeOf(WebhookEvent{})
	for i := 0; i < kind.NumField(); i++ {
		fields[strings.Split(kind.Field(i).Tag.Get("json"), ",")[0]] = true
	}
	for _, key := range append([]string{"profileId", "profileExternalId"}, webhookEventRequired...) {
		if !fields[key] {
			t.Errorf("WebhookEvent has no %q field", key)
		}
	}
}

func TestVerifyWebhookAcceptsAnyOfSeveralSignatures(t *testing.T) {
	header := signedHeaders(webhookSecret, "msg_1", time.Now(), webhookBody)
	header.Set("webhook-signature", "v1,AAAA "+header.Get("webhook-signature"))
	if _, err := VerifyWebhook(webhookSecret, []byte(webhookBody), header, DefaultWebhookTolerance); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyWebhookRejectsBadDeliveries(t *testing.T) {
	now := time.Now()
	good := func() http.Header { return signedHeaders(webhookSecret, "msg_1", now, webhookBody) }
	tampered := []byte(webhookBody + " ")
	cases := map[string]struct {
		secret string
		body   []byte
		header http.Header
		want   string
	}{
		"tampered body":  {webhookSecret, tampered, good(), "invalid_signature"},
		"wrong secret":   {"whsec_" + base64.StdEncoding.EncodeToString([]byte("another-secret-another-secret!!")), []byte(webhookBody), good(), "invalid_signature"},
		"not a secret":   {"secret", []byte(webhookBody), good(), "invalid_secret"},
		"missing header": {webhookSecret, []byte(webhookBody), http.Header{}, "missing_headers"},
		"stale":          {webhookSecret, []byte(webhookBody), signedHeaders(webhookSecret, "msg_1", now.Add(-time.Hour), webhookBody), "stale_timestamp"},
	}
	for name, c := range cases {
		_, err := VerifyWebhook(c.secret, c.body, c.header, DefaultWebhookTolerance)
		if got := reason(t, err); got != c.want {
			t.Errorf("%s: reason = %s, want %s", name, got, c.want)
		}
	}
}

func TestVerifyWebhookRejectsAnInvalidPayloadAfterTheSignature(t *testing.T) {
	body := `{"id":"x"}`
	header := signedHeaders(webhookSecret, "msg_1", time.Now(), body)
	_, err := VerifyWebhook(webhookSecret, []byte(body), header, DefaultWebhookTolerance)
	if got := reason(t, err); got != "invalid_payload" {
		t.Errorf("reason = %s", got)
	}
}

func TestWebhookErrorNeverEchoesTheSecret(t *testing.T) {
	_, err := VerifyWebhook(webhookSecret, []byte(webhookBody), http.Header{}, 0)
	if err == nil || len(err.Error()) == 0 {
		t.Fatal("expected an error")
	}
	for _, leaked := range []string{webhookSecret, webhookBody} {
		if strings.Contains(err.Error(), leaked) {
			t.Errorf("error leaks %q", leaked)
		}
	}
}

func TestWebhookPayloadShapes(t *testing.T) {
	const approval = `{"postId":"p","approvalId":"a","revision":1,"requestedBy":{"type":"api_key","id":"key"},"hasNote":false,"accountIds":[],"status":"approved","decidedBy":{"type":"user","id":"reviewer"}}`
	for _, tc := range []struct {
		kind, data string
		valid      bool
	}{
		{"post.published", `{"postId":"p","targets":[]}`, false},
		{"post.published", `{"postId":null,"revision":1,"targets":[]}`, false},
		{"post.published", `{"postId":"p","revision":"1","targets":[]}`, false},
		{"post.published", `{"postId":"p","revision":1,"targets":[{"targetId":"t"}]}`, false},
		{"post.scheduled", `{"postId":"p","revision":1,"targets":[{"targetId":"t","accountId":"a","scheduledAt":null}]}`, true},
		{"ads.budget.changed", `{"operationId":"o","accountId":"a","level":"campaign","campaignId":"c"}`, true},
		{"ads.budget.changed", `{"operationId":"o","accountId":"a","level":"ad_group","adGroupId":"g"}`, true},
		{"ads.budget.changed", `{"operationId":"o","accountId":"a","level":"campaign"}`, false},
		{"ads.budget.changed", `{"operationId":"o","accountId":"a","level":"campaign","adGroupId":"g"}`, false},
		{"post.approval.approved", approval, true},
		{"post.approval.approved", strings.Replace(approval, `{"type":"api_key","id":"key"}`, `{}`, 1), false},
		{"post.approval.approved", strings.Replace(approval, `{"type":"user","id":"reviewer"}`, `{}`, 1), false},
		{"post.approval.approved", strings.Replace(approval, `"type":"user",`, ``, 1), false},
		{"unknown", `{}`, false},
	} {
		prefix, _, _ := strings.Cut(webhookBody, `"data":`)
		body := strings.Replace(prefix, "post.published", tc.kind, 1) + `"data":` + tc.data + `}`
		header := signedHeaders(webhookSecret, "msg_1", time.Now(), body)
		event, err := VerifyWebhook(webhookSecret, []byte(body), header, DefaultWebhookTolerance)
		if tc.valid {
			if err != nil || event.Data == nil {
				t.Errorf("%s %s: %v", tc.kind, tc.data, err)
			}
		} else if reason(t, err) != "invalid_payload" {
			t.Errorf("%s %s: %v", tc.kind, tc.data, err)
		}
	}
}
