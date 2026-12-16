package pubnio

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"time"
)

// Upload sends content in numbered parts and returns the resulting intake.
// Retry with the same WithIdempotencyKey and bytes to resume. A processing
// result can be followed with Wait.
func (s *MediaService) Upload(ctx context.Context, content []byte, opts ...RequestOption) (*MediaIntake, error) {
	if len(content) == 0 || len(content) > MediaAssetMaxBytes {
		return nil, errors.New("pubnio: media must be nonempty and within MediaAssetMaxBytes")
	}
	call := newCall(opts)
	key := call.idempotencyKey()
	opts = append([]RequestOption{WithCallTimeout(MediaUploadTimeoutSeconds * time.Second)}, opts...)
	session, err := s.StartUpload(ctx, &MediaUploadStart{SizeBytes: len(content), ProfileID: call.uploadProfileID}, append(opts, WithIdempotencyKey(key))...)
	if err != nil {
		return nil, err
	}
	size := session.PartSizeBytes
	if size <= 0 || session.MediaID == "" {
		return nil, errors.New("pubnio: invalid media upload session")
	}
	state, err := s.Status(ctx, session.MediaID, opts...)
	if err != nil {
		return nil, err
	}
	if state.Status == "ready" || state.Status == "processing" {
		state.IdempotencyKey = &key
		return state, nil
	}
	progress := state.Upload
	if state.Status != "awaiting_upload" || progress == nil || progress.ReceivedPartCount < 0 || progress.ReceivedPartCount > 1+(len(content)-1)/size || len(progress.PartDigests) != progress.ReceivedPartCount {
		return nil, errors.New("pubnio: cannot resume this media upload")
	}
	for offset, number := 0, 1; offset < len(content); offset, number = offset+size, number+1 {
		part := content[offset:min(offset+size, len(content))]
		if number <= progress.ReceivedPartCount {
			digest := sha256.Sum256(part)
			if base64.RawURLEncoding.EncodeToString(digest[:]) != progress.PartDigests[number-1] {
				return nil, errors.New("pubnio: media differs from the upload session; use a new idempotency key")
			}
			continue
		}
		if _, err := s.UploadPart(ctx, session.MediaID, number, part, opts...); err != nil {
			return nil, err
		}
	}
	result, err := s.CompleteUpload(ctx, session.MediaID, opts...)
	if err != nil {
		return nil, err
	}
	result.IdempotencyKey = &key
	return result, nil
}
