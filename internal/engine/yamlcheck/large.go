package yamlcheck

import "context"

const LargeDocumentBytes = 128 << 10

var largeDecode = make(chan struct{}, 1)

// AcquireLargeParse serializes large AST builds and value extraction across
// subscriptions and rule payloads. The caller releases it after extraction.
func AcquireLargeParse(ctx context.Context, size int) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if size < LargeDocumentBytes {
		return func() {}, nil
	}
	select {
	case largeDecode <- struct{}{}:
		return func() { <-largeDecode }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
