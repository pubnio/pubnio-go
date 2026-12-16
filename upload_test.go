package pubnio

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestUploadParts(t *testing.T) {
	for _, mode := range []string{"new", "resume", "mismatch", "invalid size", "already complete", "part error"} {
		t.Run(mode, func(t *testing.T) {
			var sent []string
			client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("workspaceId") != workspace {
					t.Error("lost workspace")
				}
				body, _ := io.ReadAll(r.Body)
				path := strings.TrimPrefix(r.URL.Path, "/api/v1/media/")
				sent = append(sent, path)
				switch path {
				case "uploads":
					if mode == "resume" {
						if !strings.Contains(string(body), `"profileId":"33333333-3333-4333-8333-333333333333"`) {
							t.Errorf("missing profile: %s", body)
						}
					} else if strings.Contains(string(body), `"profileId"`) {
						t.Errorf("unexpected profile: %s", body)
					}
					if !strings.Contains(string(body), `"sizeBytes":5`) || r.Header.Get("Idempotency-Key") != "key" {
						t.Errorf("start: %s, %v", body, r.Header)
					}
					size := 2
					if mode == "invalid size" {
						size = 0
					}
					writeJSON(w, 201, fmt.Sprintf(`{"mediaId":"m","partSizeBytes":%d,"expiresAt":"2027-01-01T00:00:00Z"}`, size))
				case "m/status":
					if mode == "already complete" {
						writeJSON(w, 200, `{"mediaId":"m","status":"ready"}`)
						return
					}
					if mode == "resume" || mode == "mismatch" {
						digest := sha256.Sum256([]byte("ab"))
						if mode == "mismatch" {
							digest[0]++
						}
						writeJSON(w, 200, fmt.Sprintf(`{"mediaId":"m","status":"awaiting_upload","upload":{"expiresAt":"2027-01-01T00:00:00Z","receivedPartCount":1,"partDigests":["%s"]}}`, base64.RawURLEncoding.EncodeToString(digest[:])))
						return
					}
					writeJSON(w, 200, `{"mediaId":"m","status":"awaiting_upload","upload":{"expiresAt":"2027-01-01T00:00:00Z","receivedPartCount":0,"partDigests":[]}}`)
				case "uploads/m/parts/1", "uploads/m/parts/2", "uploads/m/parts/3":
					want := map[string]string{"1": "ab", "2": "cd", "3": "e"}[path[len(path)-1:]]
					if string(body) != want || r.Method != "PUT" {
						t.Errorf("%s %s: %q", r.Method, path, body)
					}
					if mode == "part error" {
						writeJSON(w, 400, `{"status":400,"title":"Bad part"}`)
						return
					}
					writeJSON(w, 200, fmt.Sprintf(`{"partNumber":%s}`, path[len(path)-1:]))
				case "uploads/m/complete":
					writeJSON(w, 200, `{"mediaId":"m","status":"processing"}`)
				default:
					t.Errorf("unexpected request %s", path)
				}
			})
			media := client.Workspace(workspace).Media
			if _, err := media.Upload(context.Background(), nil); err == nil {
				t.Fatal("accepted empty content")
			}
			opts := []RequestOption{WithIdempotencyKey("key")}
			if mode == "resume" {
				opts = append(opts, WithUploadProfile("33333333-3333-4333-8333-333333333333"))
			}
			result, err := media.Upload(context.Background(), []byte("abcde"), opts...)
			want := []string{"uploads", "m/status", "uploads/m/parts/1", "uploads/m/parts/2", "uploads/m/parts/3", "uploads/m/complete"}
			switch mode {
			case "resume":
				want = slices.Delete(want, 2, 3)
			case "invalid size":
				want = want[:1]
			case "already complete", "mismatch":
				want = want[:2]
			case "part error":
				want = want[:3]
			}
			if !slices.Equal(sent, want) {
				t.Errorf("sent %v, want %v", sent, want)
			}
			if mode == "invalid size" || mode == "mismatch" || mode == "part error" {
				if err == nil {
					t.Fatal("expected error")
				}
			} else if err != nil || result.MediaID != "m" || result.IdempotencyKey == nil || *result.IdempotencyKey != "key" {
				t.Fatalf("result = %+v, err = %v", result, err)
			}
		})
	}
}
