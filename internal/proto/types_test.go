package proto

import "testing"

func TestCheckCreate(t *testing.T) {
	valid := CreateTask{Type: TypePing, ClientNonce: "0123456789abcdef"}
	if err := CheckCreate(valid); err != nil {
		t.Fatal(err)
	}
	valid.ClientNonce = "short"
	if CheckCreate(valid) == nil {
		t.Fatal("short nonce accepted")
	}
}
