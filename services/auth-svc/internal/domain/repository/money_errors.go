package repository

import "errors"

var (
	ErrNotFound          = errors.New("money domain record not found")
	ErrDuplicate         = errors.New("money domain record already exists")
	ErrInvalidTransition = errors.New("invalid money domain status transition")
)
