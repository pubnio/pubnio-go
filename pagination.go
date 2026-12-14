package pubnio

import (
	"context"
	"iter"
)

// paginate yields every page of a cursor list, following nextCursor until
// hasMore is false. It stops on a repeated cursor, on hasMore without a
// cursor, and after maxPages pages when that is set. The first error ends the
// sequence.
func paginate[P any](
	ctx context.Context,
	maxPages int,
	cursor *string,
	fetch func(context.Context, *string) (*P, error),
	next func(*P) (hasMore bool, cursor *string),
) iter.Seq2[*P, error] {
	return func(yield func(*P, error) bool) {
		if maxPages < 0 {
			yield(nil, &PaginationError{Message: "WithMaxPages must be zero or more"})
			return
		}
		seen := map[string]struct{}{}
		if cursor != nil {
			seen[*cursor] = struct{}{}
		}
		for pages := 0; ; {
			page, err := fetch(ctx, cursor)
			if err != nil {
				yield(nil, err)
				return
			}
			if !yield(page, nil) {
				return
			}
			pages++
			hasMore, nextCursor := next(page)
			if !hasMore || (maxPages > 0 && pages >= maxPages) {
				return
			}
			if nextCursor == nil {
				yield(nil, &PaginationError{Message: "PubNio returned hasMore without a nextCursor for a cursor list"})
				return
			}
			if _, repeated := seen[*nextCursor]; repeated {
				yield(nil, &PaginationError{Message: "PubNio returned a repeated pagination cursor"})
				return
			}
			seen[*nextCursor] = struct{}{}
			cursor = nextCursor
		}
	}
}
