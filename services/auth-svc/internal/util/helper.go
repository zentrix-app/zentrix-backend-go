package util

import (
	"time"
)

func GetInvitationExpireTime(expiryDays int) int64 {
	return time.Now().Add(time.Duration(expiryDays) * 24 * time.Hour).Unix()
}
