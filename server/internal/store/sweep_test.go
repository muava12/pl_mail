package store

import "testing"

func TestKeepSetMembership(t *testing.T) {
	keep := map[uint32]struct{}{1: {}, 7: {}}
	if _, ok := keep[7]; !ok {
		t.Fatal("7 must be kept")
	}
	if _, ok := keep[2]; ok {
		t.Fatal("2 must be treated as gone")
	}
}
