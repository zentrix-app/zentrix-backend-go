package sender

import (
	"errors"
	"net/textproto"
	"testing"
)

func TestRecipientError_OnlyADeadMailboxIsPermanent(t *testing.T) {
	for _, tc := range []struct {
		code int
		msg  string
		want bool
	}{
		{550, "5.1.1 user unknown", true},
		{553, "mailbox name not allowed", true},
		{554, "5.7.1 relay access denied", false},
		{452, "4.2.2 mailbox full", false},
	} {
		if got := errors.Is(recipientError(&textproto.Error{Code: tc.code, Msg: tc.msg}), ErrRecipientRefused); got != tc.want {
			t.Errorf("%d %s: refused = %v, want %v", tc.code, tc.msg, got, tc.want)
		}
	}
	if errors.Is(recipientError(errors.New("connection reset")), ErrRecipientRefused) {
		t.Error("a broken connection says nothing about the mailbox")
	}
}
