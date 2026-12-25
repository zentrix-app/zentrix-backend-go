package dto

import "testing"

func TestInitialsKeepVietnameseLetters(t *testing.T) {
	for name, want := range map[string]string{"Đức": "Đ", "đỗ Văn ánh": "ĐÁ", "Minh Tran": "MT"} {
		if got := Initials(name); got != want {
			t.Errorf("%q: got %q, want %q", name, got, want)
		}
	}
}
