package database

import (
	"fmt"
	"strings"
)

// ArgsBuilder helps construct dynamic SQL queries with positional placeholders ($1, $2, ...).
type ArgsBuilder struct {
	args []any
}

// NewArgsBuilder initializes a new ArgsBuilder.
func NewArgsBuilder() *ArgsBuilder {
	return &ArgsBuilder{args: make([]any, 0, 8)}
}

// Add appends val to the argument list and returns its placeholder (e.g. "$1", "$2").
func (b *ArgsBuilder) Add(val any) string {
	b.args = append(b.args, val)
	return fmt.Sprintf("$%d", len(b.args))
}

// AddMany appends multiple arguments and returns comma-separated placeholders (e.g. "$1, $2, $3").
func (b *ArgsBuilder) AddMany(vals ...any) string {
	if len(vals) == 0 {
		return ""
	}
	placeholders := make([]string, len(vals))
	for i, v := range vals {
		placeholders[i] = b.Add(v)
	}
	return strings.Join(placeholders, ", ")
}

// Args returns the slice of accumulated arguments.
func (b *ArgsBuilder) Args() []any {
	return b.args
}

// Len returns the number of arguments accumulated.
func (b *ArgsBuilder) Len() int {
	return len(b.args)
}

// Reset clears the builder so it can be reused.
func (b *ArgsBuilder) Reset() {
	b.args = b.args[:0]
}

