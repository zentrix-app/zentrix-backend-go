package contracts

import (
	"strings"

	"github.com/google/uuid"
)

// UnclaimedEmailDomain ends the placeholder address of a client the broker placed who never signed in.
const UnclaimedEmailDomain = "@unclaimed.invalid"

// UnclaimedEmail is users.email until the first sign-in.
func UnclaimedEmail(membership uuid.UUID) string {
	return "client." + membership.String() + UnclaimedEmailDomain
}

// IsUnclaimedEmail reports a placeholder address.
func IsUnclaimedEmail(email string) bool {
	return strings.HasSuffix(strings.ToLower(email), UnclaimedEmailDomain)
}

// Undeliverable reports an address under .invalid (RFC 2606): nothing may be sent there.
func Undeliverable(email string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(email)), ".invalid")
}
