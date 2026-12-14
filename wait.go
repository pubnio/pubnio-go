package pubnio

import (
	"context"
	"errors"
	"time"
)

// A wait loop belongs in the API, not in a client: the server holds one
// request open for up to a few seconds. The loops below only chain those
// single requests until a deadline, using the generated WaitOnce operations.

const (
	// waitMargin is kept for a response to arrive before the caller's deadline.
	waitMargin = 250 * time.Millisecond
	// mediaPoll is the interval between media status reads.
	mediaPoll = 2 * time.Second
)

// pollUntil reads with the seconds the server may hold until settled reports
// true, the delay function says to stop, or the timeout passes. A timeout of
// zero reads once without holding the request.
func pollUntil[R any](
	ctx context.Context,
	timeout time.Duration,
	maxSeconds int,
	read func(ctx context.Context, seconds int) (*R, error),
	settled func(*R) bool,
	delay func(result *R, requested int, remaining time.Duration) (time.Duration, bool),
	after func(time.Duration) <-chan time.Time,
) (*R, error) {
	if timeout < 0 {
		return nil, errors.New("pubnio: the wait timeout must be zero or more")
	}
	deadline := time.Now().Add(timeout)
	for {
		requested := int((time.Until(deadline) - waitMargin) / time.Second)
		requested = max(0, min(maxSeconds, requested))
		result, err := read(ctx, requested)
		if err != nil {
			return nil, err
		}
		if settled(result) {
			return result, nil
		}
		sleep, again := delay(result, requested, time.Until(deadline))
		if !again {
			return result, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-after(sleep):
		}
	}
}

// Wait chains server waits until the post settles or timeout passes, then
// returns the last read. Check Settled: false means deliveries are still in
// flight, and RetryAfterSeconds says when to look again. A timeout of zero
// reads once. PublishWaitDefaultSeconds is a sensible timeout.
func (s *PostsService) Wait(ctx context.Context, postID string, timeout time.Duration, opts ...RequestOption) (*PublishWait, error) {
	return pollUntil(ctx, timeout, PublishWaitRequestMaxSeconds,
		func(ctx context.Context, seconds int) (*PublishWait, error) {
			return s.WaitOnce(ctx, postID, &PostsWaitOnceParams{WaitSeconds: &seconds}, opts...)
		},
		func(result *PublishWait) bool { return result.Settled },
		func(result *PublishWait, requested int, remaining time.Duration) (time.Duration, bool) {
			if requested == 0 {
				return 0, false
			}
			retry := time.Duration(0)
			if result.RetryAfterSeconds != nil {
				retry = time.Duration(*result.RetryAfterSeconds) * time.Second
			}
			return retry, retry < remaining
		},
		s.client.transport.after,
	)
}

// Wait chains server waits until the media settles (Settled) or timeout
// passes, then returns the last read. Read Media.Status for "ready" or
// "failed". A timeout of zero reads once. MediaWaitDefaultSeconds is a
// sensible timeout.
func (s *MediaService) Wait(ctx context.Context, mediaID string, timeout time.Duration, opts ...RequestOption) (*MediaWait, error) {
	return pollUntil(ctx, timeout, MediaWaitRequestMaxSeconds,
		func(ctx context.Context, seconds int) (*MediaWait, error) {
			return s.WaitOnce(ctx, mediaID, &MediaWaitOnceParams{WaitSeconds: &seconds}, opts...)
		},
		func(result *MediaWait) bool { return result.Settled },
		func(_ *MediaWait, _ int, remaining time.Duration) (time.Duration, bool) {
			return mediaPoll, remaining > mediaPoll
		},
		s.client.transport.after,
	)
}
