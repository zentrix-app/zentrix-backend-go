package security

import "golang.org/x/crypto/bcrypt"

const (
	// MinPasswordCost is the minimum bcrypt cost (useful for fast unit testing).
	MinPasswordCost = bcrypt.MinCost
	// DefaultPasswordCost is the standard bcrypt cost (10).
	DefaultPasswordCost = bcrypt.DefaultCost
)

// HashPassword hashes a plain text password using bcrypt with DefaultPasswordCost.
func HashPassword(password string) (string, error) {
	return HashPasswordWithCost(password, DefaultPasswordCost)
}

// HashPasswordWithCost hashes a plain text password using bcrypt with the specified cost.
func HashPasswordWithCost(password string, cost int) (string, error) {
	bytes, err := bcrypt.GenerateFromPassword([]byte(password), cost)
	if err != nil {
		return "", err
	}
	return string(bytes), nil
}

// CheckPassword compares a bcrypt hashed password with its possible plaintext equivalent
func CheckPassword(password, hash string) bool {
	err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	return err == nil
}
