package protocol

import "context"

// Blob is an in-process side channel. Only the digest enters the RPC ledger.
type Blob struct{ Data []byte }
type blobKey struct{}

func WithBlob(ctx context.Context, b *Blob) context.Context {
	return context.WithValue(ctx, blobKey{}, b)
}
func BlobFromContext(ctx context.Context) *Blob { b, _ := ctx.Value(blobKey{}).(*Blob); return b }
