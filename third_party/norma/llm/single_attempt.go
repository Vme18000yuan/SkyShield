package llm

import "context"

type singleAttemptKey struct{}

// WithSingleAttempt lets a host own retries for one logical model request.
// SDK connection and empty-response retries are suppressed only in this context;
// cached providers and concurrent callers retain their configured policies.
func WithSingleAttempt(ctx context.Context) context.Context {
	return context.WithValue(ctx, singleAttemptKey{}, true)
}

func IsSingleAttempt(ctx context.Context) bool {
	value, _ := ctx.Value(singleAttemptKey{}).(bool)
	return value
}
