package repository

import "testing"

func TestInitialsFromNameKeepsVietnameseLetters(t *testing.T) {
	for name, want := range map[string]string{"Đức": "Đ", "đỗ Văn ánh": "ĐÁ", "Minh Tran": "MT"} {
		if got := initialsFromName(name); got != want {
			t.Errorf("%q: got %q, want %q", name, got, want)
		}
	}
}
