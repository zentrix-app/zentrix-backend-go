package util

import "context"

type contextKey string

const UserIDKey contextKey = "userID"

func WithUserID(ctx context.Context, userID uint) context.Context {
	return context.WithValue(ctx, UserIDKey, userID)
}

func GetUserID(ctx context.Context) (uint, bool) {
	val := ctx.Value(UserIDKey)
	if id, ok := val.(uint); ok {
		return id, true
	}
	return 0, false
}
