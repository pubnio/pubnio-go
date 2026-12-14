package pubnio

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// DefaultWebhookTolerance is how far a delivery's timestamp may be from now.
const DefaultWebhookTolerance = 5 * time.Minute

// WebhookVerificationError means a webhook delivery failed signature or
// payload verification. Its message never contains the secret, headers, or
// body.
type WebhookVerificationError struct {
	// Reason is one of missing_headers, invalid_secret, invalid_signature,
	// stale_timestamp, or invalid_payload.
	Reason string
}

func (e *WebhookVerificationError) Error() string {
	switch e.Reason {
	case "missing_headers":
		return "pubnio: the webhook delivery is missing its signing headers"
	case "invalid_secret":
		return "pubnio: the webhook signing secret is not valid"
	case "invalid_signature":
		return "pubnio: the webhook signature does not match the request body"
	case "stale_timestamp":
		return "pubnio: the webhook timestamp is outside the allowed tolerance"
	case "invalid_payload":
		return "pubnio: the webhook body is not a valid PubNio event"
	}
	return "pubnio: the webhook could not be verified"
}

var (
	base64Pattern    = regexp.MustCompile(`^[A-Za-z0-9+/]+={0,2}$`)
	signaturePattern = regexp.MustCompile(`^v1,([A-Za-z0-9+/]+={0,2})$`)
	uuidPattern      = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	digitsPattern    = regexp.MustCompile(`^[0-9]+$`)
)

func decodeBase64(value string) []byte {
	if !base64Pattern.MatchString(value) {
		return nil
	}
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(decoded) == 0 {
		return nil
	}
	return decoded
}

// DecodeWebhookEvent decodes a webhook body without verifying its signature.
// Use VerifyWebhook for deliveries.
func DecodeWebhookEvent(body []byte) (*WebhookEvent, error) {
	invalid := &WebhookVerificationError{Reason: "invalid_payload"}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, invalid
	}
	for _, key := range webhookEventRequired {
		if _, ok := raw[key]; !ok {
			return nil, invalid
		}
	}
	var event WebhookEvent
	if err := json.Unmarshal(body, &event); err != nil {
		return nil, invalid
	}
	if !uuidPattern.MatchString(event.ID) ||
		!slices.Contains(KnownWebhookEventTypes, event.Type) ||
		event.Version != 1 ||
		!strings.HasSuffix(event.Timestamp, "Z") ||
		!uuidPattern.MatchString(event.WorkspaceID) ||
		event.Data == nil {
		return nil, invalid
	}
	return &event, nil
}

// VerifyWebhook verifies a PubNio webhook and returns its decoded event.
//
// It implements Standard Webhooks: an HMAC-SHA256 over
// "<webhook-id>.<webhook-timestamp>.<body>" keyed by the endpoint's whsec_
// secret, accepting several space-separated v1 signatures and comparing in
// constant time. Pass the raw request body, exactly as received, and the
// request headers. tolerance bounds the timestamp's distance from now; use
// DefaultWebhookTolerance, or zero to skip the check.
func VerifyWebhook(secret string, body []byte, header http.Header, tolerance time.Duration) (*WebhookEvent, error) {
	return verifyWebhook(secret, body, header, tolerance, time.Now())
}

func verifyWebhook(secret string, body []byte, header http.Header, tolerance time.Duration, now time.Time) (*WebhookEvent, error) {
	if tolerance < 0 {
		return nil, errors.New("pubnio: the webhook tolerance must be zero or more")
	}
	id := strings.Join(header.Values("webhook-id"), " ")
	timestampHeader := strings.Join(header.Values("webhook-timestamp"), " ")
	signatureHeader := strings.Join(header.Values("webhook-signature"), " ")
	if id == "" || timestampHeader == "" || signatureHeader == "" {
		return nil, &WebhookVerificationError{Reason: "missing_headers"}
	}
	if !digitsPattern.MatchString(timestampHeader) {
		return nil, &WebhookVerificationError{Reason: "stale_timestamp"}
	}
	seconds, err := strconv.ParseInt(timestampHeader, 10, 64)
	if err != nil {
		return nil, &WebhookVerificationError{Reason: "stale_timestamp"}
	}
	if tolerance > 0 {
		delta := now.Sub(time.Unix(seconds, 0))
		if delta < 0 {
			delta = -delta
		}
		if delta > tolerance {
			return nil, &WebhookVerificationError{Reason: "stale_timestamp"}
		}
	}
	var key []byte
	if encoded, ok := strings.CutPrefix(secret, "whsec_"); ok {
		key = decodeBase64(encoded)
	}
	if key == nil {
		return nil, &WebhookVerificationError{Reason: "invalid_secret"}
	}
	var signatures [][]byte
	for _, value := range strings.Fields(signatureHeader) {
		match := signaturePattern.FindStringSubmatch(value)
		if match == nil {
			continue
		}
		if decoded := decodeBase64(match[1]); decoded != nil {
			signatures = append(signatures, decoded)
		}
	}
	if len(signatures) == 0 {
		return nil, &WebhookVerificationError{Reason: "invalid_signature"}
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + timestampHeader + "."))
	mac.Write(body)
	expected := mac.Sum(nil)
	matched := false
	for _, signature := range signatures {
		if hmac.Equal(expected, signature) {
			matched = true
		}
	}
	if !matched {
		return nil, &WebhookVerificationError{Reason: "invalid_signature"}
	}
	return DecodeWebhookEvent(body)
}
