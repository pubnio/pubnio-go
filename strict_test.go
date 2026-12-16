package pubnio

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestStrictDecodeRejectsContractViolations(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"unknown field", `{"attemptId":"a","url":"u","extra":1}`, "unknown field"},
		{"missing required", `{"attemptId":"a"}`, `missing required field "url"`},
		{"null outside contract", `{"attemptId":"a","url":"u","expiresAt":null}`, `field "expiresAt" must not be null`},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, 200, test.body)
			})
			_, err := client.Workspace(workspace).Accounts.Connect(context.Background(), "x", nil)
			var decode *DecodeError
			if !errors.As(err, &decode) {
				t.Fatalf("err = %T %v", err, err)
			}
			if !strings.Contains(decode.Error(), test.want) {
				t.Errorf("err = %q, want %q", decode.Error(), test.want)
			}
		})
	}
}

func TestInvalidResponseEnumIsADecodeError(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 201, `{"mediaId":"m","status":"bogus"}`)
	})
	_, err := client.Workspace(workspace).Media.UploadDirect(context.Background(), []byte("png"), &MediaUploadDirectParams{MimeType: "image/png"})
	var decode *DecodeError
	if !errors.As(err, &decode) || !strings.Contains(decode.Error(), "invalid MediaIntakeStatus") {
		t.Fatalf("err = %T %v", err, err)
	}
}

func TestEnumValidationBothDirections(t *testing.T) {
	var status MediaIntakeStatus
	if err := json.Unmarshal([]byte(`"ready"`), &status); err != nil || status != MediaIntakeStatusReady {
		t.Fatalf("status = %q, err = %v", status, err)
	}
	if err := json.Unmarshal([]byte(`"bogus"`), &status); err == nil {
		t.Fatal("an invalid enum value decoded")
	}
	if _, err := json.Marshal(MediaIntakeStatus("bogus")); err == nil {
		t.Fatal("an invalid enum value marshaled")
	}
}

func TestObjectUnionMustMatchOneVariant(t *testing.T) {
	var input MediaInput
	if err := json.Unmarshal([]byte(`{"mediaId":"m1"}`), &input); err != nil {
		t.Fatal(err)
	}
	if input.MediaID == nil || *input.MediaID != "m1" {
		t.Fatalf("input = %+v", input)
	}
	for _, body := range []string{`{"mediaId":"m1","url":"https://example.com/a.jpg"}`, `{}`} {
		var rejected MediaInput
		if err := json.Unmarshal([]byte(body), &rejected); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}

func TestPostsCreateReturnsAcceptedVariant(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 202, encodeJSON(PublishAccepted{
			PostID: "p2", IdempotencyKey: "server-key", Targets: []PublishAcceptedTarget{}, Warnings: []PostIssue{},
		}))
	})
	result, err := client.Workspace(workspace).Posts.Create(context.Background(), &CreatePost{Text: Ptr("x")})
	if err != nil {
		t.Fatal(err)
	}
	if result.Accepted == nil || result.Created != nil || result.PostID != "p2" {
		t.Fatalf("result = %+v", result)
	}
	if result.Accepted.IdempotencyKey != "server-key" {
		t.Errorf("key = %q", result.Accepted.IdempotencyKey)
	}
}

func TestEmptySuccessBodyIsADecodeError(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	})
	_, err := client.Workspaces.List(context.Background())
	var decode *DecodeError
	if !errors.As(err, &decode) {
		t.Fatalf("err = %T %v", err, err)
	}
}
