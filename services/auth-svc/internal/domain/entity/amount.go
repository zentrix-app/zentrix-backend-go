package entity

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"math/big"
	"regexp"
)

var amountPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]{1,18})?$`)

// Amount is an exact, non-negative decimal amount. It intentionally stores
// the decimal representation and never converts money through float64.
type Amount string

func NewAmount(value string) (Amount, error) {
	amount := Amount(value)
	if err := amount.Validate(); err != nil {
		return "", err
	}
	return amount, nil
}

func (a Amount) Validate() error {
	if !amountPattern.MatchString(string(a)) {
		return fmt.Errorf("invalid monetary amount %q", a)
	}
	if _, ok := new(big.Rat).SetString(string(a)); !ok {
		return fmt.Errorf("invalid monetary amount %q", a)
	}
	return nil
}

func (a Amount) IsPositive() bool {
	value, ok := new(big.Rat).SetString(string(a))
	return ok && value.Sign() > 0
}

func (a Amount) Value() (driver.Value, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	return string(a), nil
}

func (a *Amount) Scan(value any) error {
	if a == nil {
		return errors.New("cannot scan Amount into nil receiver")
	}
	var raw string
	switch value := value.(type) {
	case string:
		raw = value
	case []byte:
		raw = string(value)
	default:
		return fmt.Errorf("cannot scan Amount from %T", value)
	}
	parsed, err := NewAmount(raw)
	if err != nil {
		return err
	}
	*a = parsed
	return nil
}
